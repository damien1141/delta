// Package pgs decodes HDMV PGS (Presentation Graphic Stream) subtitles —
// the image-based subtitle format used by Blu-ray rips — into timed PNG
// images. ffmpeg's own subtitle→video negotiation is broken in some builds
// (no PNG encoder, subtitle frames won't enter the filter graph), so Delta
// decodes PGS directly: ffprobe hands us the raw display-set packets, this
// package mirrors libavcodec/pgssubdec.c and renders each display set to a
// full-frame RGBA PNG the player overlays on the video.
package pgs

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os/exec"
	"strconv"
	"strings"
)

// Segment types (BD spec / libavcodec/pgssubdec.c).
const (
	segPalette      = 0x14
	segObject       = 0x15
	segPresentation = 0x16
	segWindow       = 0x17
	segDisplay      = 0x80
)

// RawPacket is one subtitle packet (a full display set) with its PTS.
type RawPacket struct {
	Pts  float64
	Data []byte
}

// Cue is a decoded display set: a full-frame PNG plus the time it appears.
// The image is video-sized so the player can overlay it aligned with the
// video for free.
type Cue struct {
	Start float64 `json:"t"`
	PNG   []byte  `json:"-"`
}

type object struct {
	id       int
	w, h     int
	rle      []byte
	complete bool // rle fully received?
}

type decoder struct {
	videoW, videoH int

	palettes map[int][256]uint32 // ARGB packed as in ffmpeg's RGBA() macro
	objects  map[int]*object

	// current presentation segment state
	presID      int
	presPalette int
	presObjects []objRef
	presPts     float64
	hasPres     bool
}

type objRef struct {
	id           int
	windowID     int
	composition  byte
	x, y         int
	cropX, cropY int
	cropW, cropH int
}

// Decode renders every display set in the packet stream. Packets must be
// ordered by PTS. A presentation segment with zero objects clears the
// screen; such cues are emitted with a nil PNG.
func Decode(packets []RawPacket) ([]*Cue, error) {
	d := &decoder{
		palettes: map[int][256]uint32{},
		objects:  map[int]*object{},
	}
	var cues []*Cue
	for _, p := range packets {
		cue, err := d.decodePacket(p)
		if err != nil {
			return cues, err
		}
		if cue != nil {
			cue.Start = p.Pts
			cues = append(cues, cue)
		}
	}
	return cues, nil
}

func (d *decoder) decodePacket(p RawPacket) (*Cue, error) {
	buf := p.Data
	end := len(buf)
	pos := 0
	var gotDisplay bool
	for pos+3 <= end {
		segType := buf[pos]
		segLen := int(binary.BigEndian.Uint16(buf[pos+1 : pos+3]))
		pos += 3
		if segLen > end-pos {
			break // truncated
		}
		data := buf[pos : pos+segLen]
		pos += segLen

		switch segType {
		case segPalette:
			d.parsePalette(data)
		case segObject:
			d.parseObject(data)
		case segPresentation:
			d.parsePresentation(data, p.Pts)
		case segWindow:
			// Window segments carry no new information (positioning comes
			// from the presentation segment). Ignored, as in ffmpeg.
		case segDisplay:
			if gotDisplay {
				break
			}
			cue := d.renderDisplay()
			gotDisplay = true
			if cue == nil {
				// Clear-screen marker: still a timing boundary, but no
				// image. Emit a nil-PNG cue.
				return &Cue{}, nil
			}
			return cue, nil
		default:
			// Unknown segment: skip.
		}
	}
	return nil, nil
}

// parsePalette mirrors parse_palette_segment: id, version, then repeated
// (color_id, Y, Cr, Cb, alpha) entries converted YUV→RGB (BT.709 above
// 576 lines, BT.601 at or below).
func (d *decoder) parsePalette(data []byte) {
	if len(data) < 2 {
		return
	}
	id := int(data[0])
	// data[1] is the palette version — skipped.
	pal := d.palettes[id]
	i := 2
	for i+4 < len(data)+1 && i+5 <= len(data) {
		colorID := int(data[i])
		y := int(data[i+1])
		cr := int(data[i+2])
		cb := int(data[i+3])
		alpha := int(data[i+4])
		i += 5

		// Exact fixed-point arithmetic from libavutil/colorspace.h
		// (SCALEBITS=10): YUV_TO_RGB1_CCIR[_BT709] + YUV_TO_RGB2_CCIR.
		cbC := cb - 128
		crC := cr - 128
		var rAdd, gAdd, bAdd int
		if d.videoH <= 0 || d.videoH > 576 {
			// HD: BT.709
			rAdd = oneHalf + fix(1.5747*255.0/224.0)*crC
			gAdd = oneHalf - fix(0.1873*255.0/224.0)*cbC - fix(0.4682*255.0/224.0)*crC
			bAdd = oneHalf + fix(1.8556*255.0/224.0)*cbC
		} else {
			// SD: BT.601
			rAdd = fix(1.40200*255.0/224.0)*crC + oneHalf
			gAdd = -fix(0.34414*255.0/224.0)*cbC - fix(0.71414*255.0/224.0)*crC + oneHalf
			bAdd = fix(1.77200*255.0/224.0)*cbC + oneHalf
		}
		yy := (y - 16) * fix(255.0/219.0)
		r := clamp255((yy + rAdd) >> scaleBits)
		g := clamp255((yy + gAdd) >> scaleBits)
		b := clamp255((yy + bAdd) >> scaleBits)
		if colorID >= 0 && colorID < 256 {
			pal[colorID] = uint32(alpha)<<24 | uint32(r)<<16 | uint32(g)<<8 | uint32(b)
		}
	}
	d.palettes[id] = pal
}

const (
	scaleBits = 10
	oneHalf   = 1 << (scaleBits - 1)
)

func fix(x float64) int { return int(x*(1<<scaleBits) + 0.5) }

func clamp255(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

// parseObject mirrors parse_object_segment: an Object Definition Segment
// carrying either the start of an RLE bitmap or appended RLE data.
func (d *decoder) parseObject(data []byte) {
	if len(data) < 4 {
		return
	}
	id := int(binary.BigEndian.Uint16(data[0:2]))
	// data[2]: object version — skipped.
	seqDesc := data[3]
	body := data[4:]

	obj := d.objects[id]
	if obj == nil {
		obj = &object{id: id}
		d.objects[id] = obj
	}

	if seqDesc&0x80 == 0 {
		// Additional RLE data appended to a previously started object.
		if obj.rle != nil && obj.complete == false {
			obj.rle = append(obj.rle, body...)
		}
		return
	}

	// Start of a new bitmap: 3-byte RLE length, 2-byte width, 2-byte height.
	if len(body) < 7 {
		return
	}
	rleLen := int(binary.BigEndian.Uint32(append([]byte{0}, body[0:3]...))) - 4
	w := int(binary.BigEndian.Uint16(body[3:5]))
	h := int(binary.BigEndian.Uint16(body[5:7]))
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 {
		return
	}
	if d.videoW == 0 {
		d.videoW, d.videoH = w, h // provisional until a PCS states the video size
	}
	obj.w, obj.h = w, h
	rle := body[7:]
	if len(rle) > rleLen && rleLen >= 0 {
		rle = rle[:rleLen]
	}
	obj.rle = rle
	obj.complete = true
}

// parsePresentation mirrors parse_presentation_segment.
func (d *decoder) parsePresentation(data []byte, pts float64) {
	if len(data) < 8 {
		return
	}
	// Video dimensions first — they govern the canvas and palette colorspace.
	d.videoW = int(binary.BigEndian.Uint16(data[0:2]))
	d.videoH = int(binary.BigEndian.Uint16(data[2:4]))
	if d.videoW <= 0 || d.videoH <= 0 {
		d.videoW, d.videoH = 1920, 1080
	}
	i := 5 // skip frame-rate byte
	if i+5 > len(data) {
		return
	}
	// d.presID = be16(data[i:i+2]); i += 2 — unused downstream.
	state := data[i+2] >> 6
	if state != 0 {
		// Epoch boundary: previous objects/palettes may be released.
		d.objects = map[int]*object{}
		d.palettes = map[int][256]uint32{}
	}
	i += 3
	i++ // palette_update_flag
	if i+2 > len(data) {
		return
	}
	d.presPalette = int(data[i])
	i++
	objCount := int(data[i])
	i++
	if objCount > 2 {
		objCount = 2
	}
	refs := make([]objRef, 0, objCount)
	for k := 0; k < objCount; k++ {
		if i+8 > len(data) {
			break
		}
		var o objRef
		o.id = int(binary.BigEndian.Uint16(data[i : i+2]))
		i += 2
		o.windowID = int(data[i])
		i++
		o.composition = data[i]
		i++
		o.x = int(binary.BigEndian.Uint16(data[i : i+2]))
		i += 2
		o.y = int(binary.BigEndian.Uint16(data[i : i+2]))
		i += 2
		if o.composition&0x80 != 0 && i+8 <= len(data) {
			o.cropX = int(binary.BigEndian.Uint16(data[i : i+2]))
			o.cropY = int(binary.BigEndian.Uint16(data[i+2 : i+4]))
			o.cropW = int(binary.BigEndian.Uint16(data[i+4 : i+6]))
			o.cropH = int(binary.BigEndian.Uint16(data[i+6 : i+8]))
			i += 8
		}
		if o.x > d.videoW || o.y > d.videoH {
			o.x, o.y = 0, 0
		}
		refs = append(refs, o)
	}
	d.presObjects = refs
	d.presPts = pts
	d.hasPres = true
}

// renderDisplay mirrors display_end_segment: composite every referenced
// object onto a full-frame canvas using the referenced palette.
func (d *decoder) renderDisplay() *Cue {
	if !d.hasPres {
		return nil
	}
	if len(d.presObjects) == 0 {
		// Presentation with no objects clears the screen.
		d.hasPres = false
		return &Cue{}
	}
	w, h := d.videoW, d.videoH
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 {
		w, h = 1920, 1080
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	pal, hasPal := d.palettes[d.presPalette]

	for _, o := range d.presObjects {
		obj := d.objects[o.id]
		if obj == nil || !obj.complete || len(obj.rle) == 0 {
			continue
		}
		bitmap := decodeRLE(obj.rle, obj.w, obj.h)
		if bitmap == nil {
			continue
		}
		srcX, srcY, srcW, srcH := 0, 0, obj.w, obj.h
		if o.composition&0x80 != 0 && o.cropW > 0 && o.cropH > 0 {
			srcX, srcY, srcW, srcH = o.cropX, o.cropY, o.cropW, o.cropH
			if srcX+srcW > obj.w {
				srcW = obj.w - srcX
			}
			if srcY+srcH > obj.h {
				srcH = obj.h - srcY
			}
		}
		for sy := 0; sy < srcH; sy++ {
			for sx := 0; sx < srcW; sx++ {
				idx := int(bitmap[(srcY+sy)*obj.w+(srcX+sx)])
				if idx == 0 {
					continue // palette index 0 = transparent
				}
				var c uint32
				if hasPal && idx < 256 {
					c = pal[idx]
				} else {
					c = 0xFFFFFFFF
				}
				dstX := o.x + sx
				dstY := o.y + sy
				if dstX < 0 || dstY < 0 || dstX >= w || dstY >= h {
					continue
				}
				a := float64((c>>24)&0xFF) / 255
				if a >= 1 {
					img.Set(dstX, dstY, color.RGBA{R: uint8((c >> 16) & 0xFF), G: uint8((c >> 8) & 0xFF), B: uint8(c & 0xFF), A: 255})
				} else if a > 0 {
					bg := img.RGBAAt(dstX, dstY)
					nr := uint8(float64((c>>16)&0xFF)*a + float64(bg.R)*(1-a))
					ng := uint8(float64((c>>8)&0xFF)*a + float64(bg.G)*(1-a))
					nb := uint8(float64(c&0xFF)*a + float64(bg.B)*(1-a))
					na := uint8(math.Min(255, float64(bg.A)/255*255*a+float64(bg.A)*(1-a)))
					img.Set(dstX, dstY, color.RGBA{R: nr, G: ng, B: nb, A: na})
				}
			}
		}
	}
	d.hasPres = false

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return &Cue{PNG: buf.Bytes()}
}

// decodeRLE mirrors libavcodec's decode_rle byte-for-byte: a flat pixel
// counter, runs of palette indices, and a zero-length run meaning "new
// line" (the bitmap is w*h pixels regardless of line padding).
func decodeRLE(rle []byte, w, h int) []byte {
	if w <= 0 || h <= 0 {
		return nil
	}
	out := make([]byte, w*h)
	pos, pixelCount, line := 0, 0, 0
	area := w * h
	get := func() (byte, bool) {
		if pos >= len(rle) {
			return 0, false
		}
		b := rle[pos]
		pos++
		return b, true
	}
	for pos < len(rle) && line < h {
		colorByte, ok := get()
		if !ok {
			break
		}
		run := 1
		if colorByte == 0x00 {
			flags, ok := get()
			if !ok {
				break
			}
			run = int(flags & 0x3f)
			if flags&0x40 != 0 {
				extra, ok := get()
				if !ok {
					break
				}
				run = (run << 8) + int(extra)
			}
			if flags&0x80 != 0 {
				colorByte, ok = get()
				if !ok {
					break
				}
			} else {
				colorByte = 0
			}
		}
		if run > 0 && pixelCount+run <= area {
			for k := 0; k < run; k++ {
				out[pixelCount+k] = colorByte
			}
			pixelCount += run
		} else if run == 0 {
			// New line. ffmpeg only warns on misalignment; keep going.
			line++
		}
	}
	return out
}

// ---- packet sourcing ----

// FetchPackets runs ffprobe's -show_data dump against a URL and returns the
// raw subtitle packets (segments + PTS) for the given subtitle stream
// ordinal. This is the byte source for Decode; ffmpeg's own decode-to-image
// path is broken in some builds, so we take the raw packets and decode here.
func FetchPackets(ctx context.Context, url string, subOrdinal int) ([]RawPacket, error) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		return nil, fmt.Errorf("ffprobe not installed")
	}
	args := []string{
		"-v", "quiet",
		"-select_streams", fmt.Sprintf("s:%d", subOrdinal),
		"-show_packets", "-show_data",
		url,
	}
	out, err := exec.CommandContext(ctx, "ffprobe", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	return parseShowData(string(out))
}

// parseShowData extracts (pts_time, hex payload) pairs from an
// ffprobe -show_data dump.
func parseShowData(text string) ([]RawPacket, error) {
	var packets []RawPacket
	var cur *RawPacket
	var hexBuf strings.Builder
	inData := false
	flush := func() {
		if cur == nil {
			return
		}
		hexStr := hexBuf.String()
		if len(hexStr) >= 2 {
			b, err := hex.DecodeString(hexStr)
			if err == nil && len(b) > 0 {
				cur.Data = b
				packets = append(packets, *cur)
			}
		}
		cur, inData = nil, false
		hexBuf.Reset()
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "[PACKET]"):
			flush()
			cur = &RawPacket{}
		case strings.HasPrefix(line, "[/PACKET]"):
			flush()
		case cur == nil:
			continue
		case strings.HasPrefix(line, "pts_time="):
			if f, err := strconv.ParseFloat(strings.TrimPrefix(line, "pts_time="), 64); err == nil {
				cur.Pts = f
			}
		case strings.HasPrefix(line, "data="):
			// The hex dump follows on subsequent lines.
			inData = true
		case inData:
			// Hex dump line: "00000000: 1600 1307 ...  <ascii gutter>".
			// Exactly 8 four-hex-digit tokens (16 bytes) precede the ASCII
			// gutter; the gutter can contain a-f letters, so only take the
			// fixed-width tokens, never scan greedily.
			colon := strings.Index(line, ": ")
			if colon != 8 {
				continue
			}
			tokens := strings.Fields(line[colon+2:])
			for i := 0; i < 8 && i < len(tokens); i++ {
				t := tokens[i]
				if len(t) == 4 && isHexToken(t) {
					hexBuf.WriteString(t)
				} else {
					break
				}
			}
		}
	}
	flush()
	return packets, nil
}

func isHexToken(t string) bool {
	if len(t) < 2 || len(t) > 4 || len(t)%2 != 0 {
		return false
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
