// Package remux streams ffmpeg-processed variants of a torrent file:
//
//   - audio-track selection: remux the video (stream copy) with a single
//     chosen audio track into fragmented MP4, piped straight to the browser
//     so playback starts without waiting for the whole remux;
//   - subtitle extraction: pull an embedded text subtitle track out as
//     WebVTT (or SRT) for the <track> element.
//
// Both read the file through the engine's HTTP stream endpoint, so piece
// priority and range support come for free.
package remux

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// HaveFFmpeg reports whether ffmpeg is available on PATH.
func HaveFFmpeg() bool {
	_, err := exec.LookPath("ffmpeg")
	return err == nil
}

// fmp4Flags produce a fragmented MP4 that plays progressively from a pipe.
// delay_moov is required when the audio codec can't write its sample
// description up front (AC3, etc.): moov is deferred until the first audio
// packet, which a pipe supports but a plain mp4 muxer refuses.
const fmp4Flags = "+frag_keyframe+empty_moov+default_base_moof+delay_moov"

// StreamAudio remuxes the input with only the audio track at per-type
// ordinal `audioOrd` (0 = first audio stream — NOT the global ffprobe index)
// and writes fragmented MP4 to w. If a pure stream-copy remux fails before
// any bytes reach the client — typically audio the MP4 container can't hold
// (DTS, TrueHD) — it retries once, transcoding just the audio to AAC while
// the video stays a copy. The bool reports whether any byte reached the
// client, so callers can still send a clean error response.
func StreamAudio(ctx context.Context, w http.ResponseWriter, inputURL string, audioOrd int) (bool, error) {
	if !HaveFFmpeg() {
		return false, fmt.Errorf("ffmpeg is not installed")
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")

	base := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-i", inputURL,
		"-map", "0:v:0",
		"-map", fmt.Sprintf("0:a:%d", audioOrd),
	}
	tail := []string{"-movflags", fmp4Flags, "-f", "mp4", "pipe:1"}

	sw := &trackingWriter{w: w}
	if err := runFFmpeg(ctx, append(base, append([]string{"-c", "copy"}, tail...)...), sw); err == nil {
		return true, nil
	}
	// Copy failed; if we already sent bytes we can't cleanly restart —
	// surface the error instead of doubling the output.
	if sw.wrote {
		return true, fmt.Errorf("ffmpeg remux failed mid-stream")
	}
	err := runFFmpeg(ctx, append(base, append([]string{"-c:v", "copy", "-c:a", "aac", "-b:a", "192k"}, tail...)...), w)
	return sw.wrote, err
}

func runFFmpeg(ctx context.Context, args []string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	return cmd.Run()
}

// trackingWriter records whether anything has been written to the response,
// so a failed remux can be retried only while the response is still clean.
type trackingWriter struct {
	w     http.ResponseWriter
	wrote bool
}

func (t *trackingWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		t.wrote = true
	}
	return t.w.Write(p)
}

// ExtractSubs extracts the embedded subtitle track at per-type ordinal
// `subOrd` (0 = first subtitle stream — NOT the global ffprobe index) as
// WebVTT (falling back to SRT). The result is cached under cacheDir and served from there on
// subsequent calls. Image-based subs (PGS/DVD) can't be converted — they
// return an error the UI surfaces.
func ExtractSubs(ctx context.Context, cacheDir, hash string, fileIdx, subOrd int, inputURL string) (path string, contentType string, err error) {
	cached := filepath.Join(cacheDir, "subs", fmt.Sprintf("%s-%d-%d.vtt", hash, fileIdx, subOrd))
	if b, err := os.ReadFile(cached); err == nil && len(b) > 0 {
		return cached, "text/vtt", nil
	}
	if !HaveFFmpeg() {
		return "", "", fmt.Errorf("ffmpeg is not installed")
	}
	if err := os.MkdirAll(filepath.Dir(cached), 0o755); err != nil {
		return "", "", err
	}

	// Try WebVTT first (text subs convert cleanly).
	vttPath := cached
	if err := runExtract(ctx, inputURL, subOrd, vttPath, "webvtt"); err == nil {
		return vttPath, "text/vtt", nil
	}
	// Fall back to SRT (some encoders prefer it); convert to VTT for the
	// browser's <track> element.
	srtPath := strings.TrimSuffix(vttPath, ".vtt") + ".srt"
	if err := runExtract(ctx, inputURL, subOrd, srtPath, "srt"); err != nil {
		return "", "", fmt.Errorf("subtitle track %d is image-based or unreadable: %w", subOrd, err)
	}
	data, err := os.ReadFile(srtPath)
	if err != nil {
		return "", "", err
	}
	if err := os.WriteFile(vttPath, []byte(SRTToVTT(string(data))), 0o644); err != nil {
		return "", "", err
	}
	return vttPath, "text/vtt", nil
}

func runExtract(ctx context.Context, inputURL string, subIdx int, outPath, format string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-i", inputURL,
		"-map", fmt.Sprintf("0:s:%d", subIdx),
		"-c:s", format,
		"-y", outPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SRTToVTT converts SRT subtitle text to WebVTT (the format <track> needs).
func SRTToVTT(srt string) string {
	srt = strings.ReplaceAll(srt, "\r\n", "\n")
	out := "WEBVTT\n\n" + srt
	// SRT uses "00:00:01,000 -> 00:00:04,000"; VTT wants dots.
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if strings.Contains(l, "-->") {
			lines[i] = strings.ReplaceAll(l, ",", ".")
		}
	}
	return strings.Join(lines, "\n")
}

var _ = strconv.Itoa
