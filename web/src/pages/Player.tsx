// The player: fullscreen video with custom controls in the design language.
//
// Features wired here:
//   - resume from watch history (server-side, per media key)
//   - 5s position heartbeat + final save on leave (keepalive fetch)
//   - audio track selector (server remuxes the chosen track to fMP4)
//   - subtitle selector (embedded tracks extracted to WebVTT, plus .srt/
//     .vtt files shipped inside the torrent)
//   - intro skip (user-set markers, "Skip intro" button inside the window)
//   - keyboard controls, fullscreen, volume
//
// URL params:
//   local:  /watch?src=local&id=N&key=K&title=T
//   stream: /watch?src=stream&hash=H&idx=N&key=K&title=T[&meta=type:id]

import { useCallback, useEffect, useRef, useState } from 'preact/compat';
import {
  Play, Pause, Volume2, VolumeX, Maximize, Minimize, ChevronLeft,
  Subtitles, Headphones, SkipForward, Loader2, AlertTriangle,
} from 'lucide-preact';
import { api, type Progress, type Skips, type TorrentFile, type TracksResponse } from '../api';
import { navigate, useRoute } from '../router';
import { toast } from '../components/Toast';

interface SubOption {
  id: string;
  label: string;
  url: string;
  /** Image-based (PGS/DVD) subs are decoded server-side into timed PNGs. */
  pgs?: boolean;
}

export function Player() {
  const route = useRoute();
  const src = route.query.get('src') ?? 'stream';
  const key = route.query.get('key') ?? '';
  const title = route.query.get('title') ?? 'Delta';
  const isLocal = src === 'local';
  const localId = route.query.get('id') ?? '';
  const hash = route.query.get('hash') ?? '';
  const fileIdx = Number(route.query.get('idx') ?? '0');

  const videoRef = useRef<HTMLVideoElement>(null);
  const shellRef = useRef<HTMLDivElement>(null);

  // ---- source URLs ----
  const directUrl = isLocal
    ? `/api/local/${localId}`
    : `/api/stream/${hash}/${fileIdx}`;
  const remuxUrlFor = useCallback(
    (audioIdx: number) =>
      isLocal
        ? `/api/remux/local/${localId}?audio=${audioIdx}`
        : `/api/remux/${hash}/${fileIdx}?audio=${audioIdx}`,
    [isLocal, localId, hash, fileIdx],
  );
  const tracksUrl = isLocal ? `/api/tracks/local/${localId}` : `/api/tracks/${hash}/${fileIdx}`;
  const subExtractUrl = useCallback(
    (track: number) =>
      isLocal
        ? `/api/subs/local/${localId}?track=${track}`
        : `/api/subs/${hash}/${fileIdx}?track=${track}`,
    [isLocal, localId, hash, fileIdx],
  );
  const pgsCuesUrl = useCallback(
    (track: number) =>
      isLocal
        ? `/api/subs/local/${localId}/pgs?track=${track}`
        : `/api/subs/${hash}/${fileIdx}/pgs?track=${track}`,
    [isLocal, localId, hash, fileIdx],
  );

  // ---- playback state ----
  const [playing, setPlaying] = useState(false);
  const [time, setTime] = useState(0);
  const [duration, setDuration] = useState(0);
  const [buffered, setBuffered] = useState(0);
  const [volume, setVolume] = useState(1);
  const [muted, setMuted] = useState(false);
  const [fullscreen, setFullscreen] = useState(false);
  const [controlsVisible, setControlsVisible] = useState(true);
  const [ready, setReady] = useState(false);
  const [fatalError, setFatalError] = useState<string | null>(null);

  // ---- source switching (audio track) ----
  const [audioIdx, setAudioIdx] = useState<number | null>(null);
  const pendingSeek = useRef<{ t: number; wasPlaying: boolean } | null>(null);
  const [srcUrl, setSrcUrl] = useState(directUrl);
  // Auto-fallback: containers the browser can't play natively (mkv in
  // Chrome, …) error out; retry once through the remux pipeline.
  const fallbackTried = useRef(false);

  useEffect(() => {
    setSrcUrl(directUrl);
    setAudioIdx(null);
    fallbackTried.current = false;
  }, [directUrl]);

  // ---- tracks / subtitles ----
  const [tracks, setTracks] = useState<TracksResponse | null>(null);
  const [probingTracks, setProbingTracks] = useState(true);
  const [subFiles, setSubFiles] = useState<TorrentFile[]>([]);
  const [subMenu, setSubMenu] = useState(false);
  const [audioMenu, setAudioMenu] = useState(false);
  const [skipMenu, setSkipMenu] = useState(false);
  const [selectedSub, setSelectedSub] = useState('off');

  const subOptions: SubOption[] = [
    { id: 'off', label: 'Off', url: '' },
    ...(tracks?.subs ?? []).map(t => {
      // Image-based subs (PGS, DVD/VobSub bitmaps) can't be converted to
      // text, but Delta decodes them into timed PNG overlays server-side.
      const image = /hdmv_pgs|dvd_subtitle|vobsub|xsub/.test((t.codec ?? '').toLowerCase());
      return {
        id: `emb-${t.index}`,
        label: `${t.lang || t.title || `Track ${t.index + 1}`} (${t.codec ?? 'text'})${image ? ' — image' : ''}`,
        url: image ? pgsCuesUrl(t.index) : subExtractUrl(t.index),
        pgs: image,
      };
    }),
    ...subFiles.map(f => ({
      id: `file-${f.index}`,
      label: f.path.split('/').pop() ?? f.path,
      url: `/api/subfile/${hash}/${f.index}`,
    })),
  ];

  // ---- skips (intro) ----
  const [skips, setSkips] = useState<Skips | null>(null);

  // ---- history resume ----
  const resumed = useRef(false);

  // ---- download progress (player status display) ----
  const [progress, setProgress] = useState<Progress | null>(null);
  useEffect(() => {
    if (isLocal || !hash || ready) return;
    let live = true;
    const poll = async () => {
      try {
        const p = await api.getProgress(hash, fileIdx);
        if (live) setProgress(p);
      } catch {
        // torrent not loaded yet — keep the generic message
      }
    };
    poll();
    const iv = window.setInterval(poll, 2000);
    return () => {
      live = false;
      window.clearInterval(iv);
    };
  }, [isLocal, hash, fileIdx, ready]);

  const fetchAll = useCallback(async () => {
    setProbingTracks(true);
    try {
      const t = await api.getTracksRaw(tracksUrl);
      setTracks(t);
    } catch {
      // probing can fail (slow swarm, no ffprobe); menus just stay empty
      setTracks(null);
    } finally {
      setProbingTracks(false);
    }
    if (!isLocal && hash) {
      api
        .getTorrentFiles(hash)
        .then(fl => {
          setSubFiles(
            fl.files.filter(f => /\.(srt|vtt|ass)$/i.test(f.path)),
          );
        })
        .catch(() => setSubFiles([]));
    }
    if (key) {
      api.getSkips(key).then(setSkips).catch(() => {});
    }
  }, [tracksUrl, isLocal, hash, key]);

  useEffect(() => {
    fetchAll();
  }, [fetchAll]);

  // history heartbeat
  useEffect(() => {
    if (!key) return;
    // Remember which torrent backed this session so "Continue" can resume
    // the exact stream (torrent streams have no stable page to return to).
    const src = !isLocal && hash ? { hash, idx: fileIdx } : undefined;
    const iv = window.setInterval(() => {
      const v = videoRef.current;
      if (v && !v.paused && v.duration > 0) {
        api.putHistory(key, v.currentTime, v.duration, src).catch(() => {});
      }
    }, 5000);
    const onLeave = () => {
      const v = videoRef.current;
      if (v && v.duration > 0 && v.currentTime > 5) {
        // keepalive so the request survives page unload
        fetch('/api/history', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            media_key: key,
            position: v.currentTime,
            duration: v.duration,
            ...(src ? { src_hash: src.hash, src_idx: src.idx } : {}),
          }),
          keepalive: true,
        }).catch(() => {});
      }
    };
    window.addEventListener('pagehide', onLeave);
    return () => {
      window.clearInterval(iv);
      window.removeEventListener('pagehide', onLeave);
      onLeave();
    };
  }, [key]);

  // ---- video events ----
  const onLoadedMetadata = () => {
    const v = videoRef.current;
    if (!v) return;
    setDuration(v.duration);
    setReady(true);
    // pending seek after an audio-track switch
    if (pendingSeek.current) {
      const { t, wasPlaying } = pendingSeek.current;
      pendingSeek.current = null;
      if (t > 1) v.currentTime = t;
      if (wasPlaying) v.play().catch(() => {});
      return;
    }
    // resume from history (once)
    if (!resumed.current && key) {
      resumed.current = true;
      api
        .getHistory(key)
        .then(h => {
          if (h.position > 15 && h.position < v.duration - 60) {
            v.currentTime = h.position;
            toast('info', `Resumed from ${formatTime(h.position)}`);
          }
        })
        .catch(() => {});
    }
  };

  const onError = () => {
    const v = videoRef.current;
    if (!v) return;
    // Container the browser can't play natively → retry via remux.
    if (!fallbackTried.current && audioIdx === null) {
      fallbackTried.current = true;
      toast('info', 'Format not directly playable — remuxing through the server…');
      const t = v.currentTime;
      pendingSeek.current = { t, wasPlaying: false };
      setSrcUrl(remuxUrlFor(0));
      return;
    }
    setFatalError(v.error?.message ?? 'Playback failed');
  };

  const onTimeUpdate = () => {
    const v = videoRef.current;
    if (!v) return;
    setTime(v.currentTime);
    if (v.buffered.length > 0) {
      setBuffered(v.buffered.end(v.buffered.length - 1));
    }
  };

  // ---- controls ----
  const hideTimer = useRef(0);
  const pokeControls = useCallback(() => {
    setControlsVisible(true);
    window.clearTimeout(hideTimer.current);
    hideTimer.current = window.setTimeout(() => {
      if (videoRef.current && !videoRef.current.paused) setControlsVisible(false);
    }, 2600);
  }, []);

  const togglePlay = useCallback(() => {
    const v = videoRef.current;
    if (!v) return;
    if (v.paused) v.play().catch(() => {});
    else v.pause();
    pokeControls();
  }, [pokeControls]);

  const seekBy = useCallback(
    (delta: number) => {
      const v = videoRef.current;
      if (!v) return;
      v.currentTime = Math.max(0, Math.min(v.duration || 0, v.currentTime + delta));
      pokeControls();
    },
    [pokeControls],
  );

  const seekTo = useCallback(
    (frac: number) => {
      const v = videoRef.current;
      if (!v || !v.duration) return;
      v.currentTime = frac * v.duration;
    },
    [],
  );

  const toggleFullscreen = useCallback(() => {
    const el = shellRef.current;
    if (!el) return;
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {});
    } else {
      el.requestFullscreen().catch(() => {});
    }
  }, []);

  const toggleMute = useCallback(() => {
    const v = videoRef.current;
    if (!v) return;
    v.muted = !v.muted;
    setMuted(v.muted);
  }, []);

  useEffect(() => {
    const onFs = () => setFullscreen(!!document.fullscreenElement);
    document.addEventListener('fullscreenchange', onFs);
    return () => document.removeEventListener('fullscreenchange', onFs);
  }, []);

  // keyboard
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = document.activeElement;
      if (el instanceof HTMLInputElement) return;
      switch (e.key) {
        case ' ':
        case 'k':
          e.preventDefault();
          togglePlay();
          break;
        case 'ArrowLeft':
        case 'j':
          e.preventDefault();
          seekBy(-10);
          break;
        case 'ArrowRight':
        case 'l':
          e.preventDefault();
          seekBy(10);
          break;
        case 'f':
          toggleFullscreen();
          break;
        case 'm':
          toggleMute();
          break;
        case 'Escape':
          if (!document.fullscreenElement) navigate('/');
          break;
      }
      pokeControls();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [togglePlay, seekBy, toggleFullscreen, toggleMute, pokeControls]);

  // volume
  useEffect(() => {
    const v = videoRef.current;
    if (v) {
      v.volume = volume;
      v.muted = muted;
    }
  }, [volume, muted]);

  // ---- subtitle loading ----
  // Selecting a subtitle fetches its text up front (embedded tracks are
  // extracted server-side, which can take a while on a cold torrent), then
  // hands the browser a blob URL. Failures surface as toasts instead of a
  // silently empty <track>.
  const [subSrc, setSubSrc] = useState<string | null>(null);
  const [subLoading, setSubLoading] = useState(false);
  const subBlobRef = useRef<string | null>(null);

  useEffect(() => {
    const opt = subOptions.find(o => o.id === selectedSub);
    if (!opt || opt.id === 'off' || !opt.url) {
      setSubSrc(null);
      return;
    }
    let live = true;
    setSubSrc(null);
    setPgs(null);
    setSubLoading(true);
    fetch(opt.url)
      .then(r => {
        if (!r.ok) throw new Error(`HTTP ${r.status}`);
        return r.json();
      })
      .then(async (data: { format?: string; ord?: number; cues?: { t: number; file: string }[] }) => {
        if (!live) return;
        if (opt.pgs && data.format === 'pgs') {
          // Image subs: cue list + image base URL; synced below.
          const base = opt.url.split('?')[0] + '/' + data.ord + '/';
          setPgs({ cues: data.cues ?? [], base });
          setSubLoading(false);
          return;
        }
        // Text subs: refetch as text (we asked for JSON above only for pgs).
        const resp = await fetch(opt.url);
        if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
        const text = await resp.text();
        if (!live) return;
        const blob = new Blob([ensureVtt(text)], { type: 'text/vtt' });
        const url = URL.createObjectURL(blob);
        if (subBlobRef.current) URL.revokeObjectURL(subBlobRef.current);
        subBlobRef.current = url;
        setSubSrc(url);
        setSubLoading(false);
      })
      .catch(e => {
        if (!live) return;
        setSubLoading(false);
        toast(
          'error',
          `Subtitle "${opt.label}" failed to load — ${
            (e as Error).message
          }. Image-based subs (PGS/DVD) can't be converted; try a text subtitle or a .srt file from the torrent.`,
        );
      });
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedSub]);

  // ---- PGS image overlay ----
  // Decoded display sets are full-frame PNGs; the overlay img is aligned
  // to the video's letterboxed content rectangle so positioning comes for
  // free. The active cue is the last one at or before the current time.
  const [pgs, setPgs] = useState<{ cues: { t: number; file: string }[]; base: string } | null>(null);
  const [pgsImg, setPgsImg] = useState<string | null>(null);
  // Subtitle sync offset (seconds); positive = show later. Persisted so a
  // one-time calibration sticks. PGS packet timing is usually exact, but
  // release timing and browser decode latency vary.
  const [subDelay, setSubDelay] = useState<number>(() => {
    const v = Number(localStorage.getItem('delta:subdelay'));
    return Number.isFinite(v) ? v : 0;
  });
  const adjustSubDelay = (d: number) => {
    setSubDelay(prev => {
      const next = Math.round((prev + d) * 10) / 10;
      localStorage.setItem('delta:subdelay', String(next));
      return next;
    });
  };
  const [pgsRect, setPgsRect] = useState({ left: 0, top: 0, width: 0, height: 0 });

  useEffect(() => {
    if (!pgs) {
      setPgsImg(null);
      return;
    }
    const v = videoRef.current;
    if (!v) return;

    const contentRect = () => {
      const vw = v.videoWidth, vh = v.videoHeight;
      const cw = v.clientWidth, ch = v.clientHeight;
      if (!vw || !vh || !cw || !ch) return null;
      const scale = Math.min(cw / vw, ch / vh);
      const w = vw * scale, h = vh * scale;
      return { left: (cw - w) / 2, top: (ch - h) / 2, width: w, height: h };
    };

    const sync = () => {
      const t = v.currentTime - subDelay;
      let active = -1;
      for (let i = 0; i < pgs.cues.length; i++) {
        const cue = pgs.cues[i];
        if (!cue) break;
        if (cue.t <= t + 0.05) active = i;
        else break;
      }
      const rect = contentRect();
      if (rect) setPgsRect(rect);
      if (active >= 0) {
        const cue = pgs.cues[active];
        setPgsImg(cue ? pgs.base + cue.file : null);
        // Prefetch and eagerly decode the next couple of cues so the
        // switch to them doesn't pay fetch+decode latency.
        for (let k = 1; k <= 2; k++) {
          const nxt = pgs.cues[active + k];
          if (nxt) {
            const img = new Image();
            img.src = pgs.base + nxt.file;
            img.decode().catch(() => {});
          }
        }
      } else {
        setPgsImg(null);
      }
    };

    // timeupdate fires at ~250ms granularity — too coarse for subtitles.
    // Poll the clock each animation frame instead (~16ms).
    let rafId = 0;
    const loop = () => {
      sync();
      rafId = requestAnimationFrame(loop);
    };
    rafId = requestAnimationFrame(loop);
    window.addEventListener('resize', sync);
    return () => {
      cancelAnimationFrame(rafId);
      window.removeEventListener('resize', sync);
    };
  }, [pgs, subDelay]);

  // make sure the loaded track is showing (TextTrackList updates can lag
  // the DOM insertion by a tick, so retry briefly)
  useEffect(() => {
    if (!subSrc) return;
    let attempts = 0;
    const apply = () => {
      const v = videoRef.current;
      if (!v) return;
      let applied = false;
      for (let i = 0; i < v.textTracks.length; i++) {
        const tt = v.textTracks[i];
        if (!tt) continue;
        if (tt.kind === 'subtitles' || tt.kind === 'captions') {
          tt.mode = 'showing';
          applied = true;
        }
      }
      if (!applied && attempts++ < 10) window.setTimeout(apply, 150);
    };
    apply();
  }, [subSrc]);

  useEffect(
    () => () => {
      if (subBlobRef.current) URL.revokeObjectURL(subBlobRef.current);
    },
    [],
  );

  // ---- audio track switching ----
  function selectAudio(idx: number | null) {
    const v = videoRef.current;
    setAudioMenu(false);
    if (!v) return;
    pendingSeek.current = { t: v.currentTime, wasPlaying: !v.paused };
    setAudioIdx(idx);
    setSrcUrl(idx === null ? directUrl : remuxUrlFor(idx));
  }

  // ---- intro skip ----
  const inIntroWindow =
    skips?.intro_start != null &&
    skips?.intro_end != null &&
    time >= (skips.intro_start ?? 0) - 20 &&
    time <= (skips.intro_end ?? 0);

  async function setMarker(which: 'start' | 'end') {
    const v = videoRef.current;
    if (!v) return;
    const next: Skips = {
      media_key: key,
      intro_start: which === 'start' ? v.currentTime : skips?.intro_start ?? null,
      intro_end: which === 'end' ? v.currentTime : skips?.intro_end ?? null,
    };
    setSkips(next);
    await api
      .putSkips(key, next.intro_start ?? null, next.intro_end ?? null)
      .then(() => toast('success', `Intro ${which} set at ${formatTime(next.intro_start ?? next.intro_end ?? 0)}`))
      .catch(e => toast('error', (e as Error).message));
    setSkipMenu(false);
  }

  async function clearMarkers() {
    setSkips({ media_key: key, intro_start: null, intro_end: null });
    await api.putSkips(key, null, null).catch(e => toast('error', (e as Error).message));
    setSkipMenu(false);
  }

  // ---- seek bar ----
  const seekBarRef = useRef<HTMLDivElement>(null);
  function seekFromEvent(e: MouseEvent) {
    const bar = seekBarRef.current;
    const v = videoRef.current;
    if (!bar || !v || !v.duration) return;
    const rect = bar.getBoundingClientRect();
    seekTo(Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width)));
  }

  const activeMenu = subMenu ? 'subs' : audioMenu ? 'audio' : skipMenu ? 'skip' : null;
  function closeMenus() {
    setSubMenu(false);
    setAudioMenu(false);
    setSkipMenu(false);
  }

  return (
    <div
      ref={shellRef}
      className={`player-shell h-full w-full ${controlsVisible ? 'controls-visible' : ''}`}
      onMouseMove={pokeControls}
      onClick={e => {
        // clicking the video area toggles playback; control clicks stopPropagation
        if ((e.target as HTMLElement).closest('.ctrl-area')) return;
        togglePlay();
      }}
    >
      <video
        ref={videoRef}
        src={srcUrl}
        preload="auto"
        onLoadedMetadata={onLoadedMetadata}
        onPlay={() => { setPlaying(true); pokeControls(); }}
        onPause={() => { setPlaying(false); setControlsVisible(true); }}
        onTimeUpdate={onTimeUpdate}
        onError={onError}
        playsInline
      >
        {subSrc && (
          <track kind="subtitles" label="subtitles" src={subSrc} default />
        )}
      </video>

      {/* PGS image subtitle overlay (aligned to the video content rect) */}
      {pgsImg && (
        <img
          src={pgsImg}
          alt=""
          aria-hidden
          draggable={false}
          className="pointer-events-none absolute select-none"
          style={{ left: pgsRect.left, top: pgsRect.top, width: pgsRect.width, height: pgsRect.height }}
        />
      )}

      {/* loading / fatal overlays */}
      {!ready && !fatalError && (
        <div className="absolute inset-0 flex items-center justify-center bg-black/60">
          <div className="flex flex-col items-center gap-3">
            <Loader2 size={26} className="animate-spin text-seal" />
            <span className="text-[12px] text-white/70">
              {isLocal
                ? 'Loading…'
                : progress?.found && progress.total > 0
                  ? `Downloading torrent… ${Math.floor((progress.completed / progress.total) * 100)}%`
                  : 'Connecting to peers…'}
            </span>
          </div>
        </div>
      )}
      {fatalError && (
        <div className="absolute inset-0 flex items-center justify-center bg-black/80">
          <div className="flex max-w-md flex-col items-center gap-3 text-center">
            <AlertTriangle size={26} className="text-cinnabar" />
            <p className="text-[13px] text-white/85">{fatalError}</p>
            <button
              className="ctrl-area rounded-lg bg-seal px-4 py-2 text-[13px] text-on-seal"
              onClick={() => navigate('/')}
            >
              Back
            </button>
          </div>
        </div>
      )}

      {/* intro skip */}
      {inIntroWindow && (
        <button
          className="ctrl-area absolute bottom-24 right-6 z-10 rounded-lg bg-seal px-4 py-2 text-[13px] font-medium text-on-seal shadow-lg transition-transform duration-fast hover:scale-[1.03]"
          onClick={e => {
            e.stopPropagation();
            const v = videoRef.current;
            if (v && skips?.intro_end != null) v.currentTime = skips.intro_end + 0.5;
          }}
        >
          Skip intro <SkipForward size={13} className="ml-1 inline" />
        </button>
      )}

      {/* controls scrim */}
      <div className="controls-scrim">
        {/* top bar */}
        <div className="ctrl-area flex items-center gap-3 px-5 pt-4">
          <button
            className="ctrl-btn"
            onClick={e => {
              e.stopPropagation();
              navigate('/');
            }}
            aria-label="Back"
          >
            <ChevronLeft size={20} />
          </button>
          <span className="truncate text-[14px] font-medium text-white/90">{title}</span>
          {probingTracks && (
            <span className="chip ml-2 bg-white/10 text-white/60">
              <Loader2 size={10} className="animate-spin" /> probing tracks…
            </span>
          )}
          {subLoading && (
            <span className="chip ml-2 bg-white/10 text-white/60">
              <Loader2 size={10} className="animate-spin" /> loading subtitles…
            </span>
          )}
        </div>

        <div />

        {/* bottom bar */}
        <div className="ctrl-area px-5 pb-4">
          {/* seek bar */}
          <div
            ref={seekBarRef}
            className="seek-bar mb-2"
            onClick={e => {
              e.stopPropagation();
              seekFromEvent(e as MouseEvent);
            }}
          >
            <div className="seek-track" />
            {duration > 0 && (
              <div
                className="seek-buffered"
                style={{ width: `${(buffered / duration) * 100}%` }}
              />
            )}
            <div
              className="seek-fill"
              style={{ width: duration > 0 ? `${(time / duration) * 100}%` : '0%' }}
            />
            {skips?.intro_start != null && duration > 0 && (
              <div
                className="seek-marker"
                style={{ left: `${(skips.intro_start / duration) * 100}%` }}
                title="Intro"
              />
            )}
            {skips?.intro_end != null && duration > 0 && (
              <div
                className="seek-marker"
                style={{ left: `${(skips.intro_end / duration) * 100}%` }}
                title="Intro end"
              />
            )}
          </div>

          <div className="flex items-center gap-1.5">
            <button className="ctrl-btn" onClick={e => { e.stopPropagation(); togglePlay(); }} aria-label={playing ? 'Pause' : 'Play'}>
              {playing ? <Pause size={20} /> : <Play size={20} />}
            </button>
            <button className="ctrl-btn" onClick={e => { e.stopPropagation(); seekBy(-10); }} aria-label="Back 10 seconds">
              <span className="font-mono text-[10px]">-10</span>
            </button>
            <button className="ctrl-btn" onClick={e => { e.stopPropagation(); seekBy(10); }} aria-label="Forward 10 seconds">
              <span className="font-mono text-[10px]">+10</span>
            </button>

            <div className="relative flex items-center gap-1">
              <button className="ctrl-btn" onClick={e => { e.stopPropagation(); toggleMute(); }} aria-label="Mute">
                {muted || volume === 0 ? <VolumeX size={18} /> : <Volume2 size={18} />}
              </button>
              <input
                type="range"
                min={0}
                max={1}
                step={0.05}
                value={muted ? 0 : volume}
                onChange={e => {
                  setMuted(false);
                  setVolume(Number(e.currentTarget.value));
                }}
                onClick={e => e.stopPropagation()}
                className="w-20 accent-seal"
                aria-label="Volume"
              />
            </div>

            <span className="ml-2 font-mono text-[11.5px] text-white/75">
              {formatTime(time)} / {duration ? formatTime(duration) : '--:--'}
            </span>

            <div className="ml-auto flex items-center gap-1.5">
              {/* subtitles */}
              <div className="relative">
                <button
                  className={`ctrl-btn ${selectedSub !== 'off' ? 'active' : ''}`}
                  onClick={e => { e.stopPropagation(); setAudioMenu(false); setSkipMenu(false); setSubMenu(v => !v); }}
                  aria-label="Subtitles"
                >
                  <Subtitles size={18} />
                </button>
                {subMenu && (
                  <Menu
                    onClose={() => setSubMenu(false)}
                    title="Subtitles"
                    items={[
                      ...subOptions.map(o => ({
                        label: o.label,
                        selected: selectedSub === o.id,
                        onClick: () => { setSelectedSub(o.id); setSubMenu(false); },
                      })),
                      {
                        label: `Subtitle sync: ${subDelay > 0 ? '+' : ''}${subDelay}s`,
                        selected: false,
                        onClick: () => {},
                      },
                      { label: 'Sync earlier (−0.5s)', selected: false, onClick: () => adjustSubDelay(-0.5) },
                      { label: 'Sync later (+0.5s)', selected: false, onClick: () => adjustSubDelay(0.5) },
                    ]}
                  />
                )}
              </div>

              {/* audio tracks */}
              <div className="relative">
                <button
                  className={`ctrl-btn ${audioIdx !== null ? 'active' : ''}`}
                  onClick={e => { e.stopPropagation(); setSubMenu(false); setSkipMenu(false); setAudioMenu(v => !v); }}
                  aria-label="Audio track"
                >
                  <Headphones size={18} />
                </button>
                {audioMenu && (
                  <Menu
                    onClose={() => setAudioMenu(false)}
                    title="Audio"
                    items={[
                      { label: 'Original (direct)', selected: audioIdx === null, onClick: () => selectAudio(null) },
                      ...(tracks?.audio ?? []).map(t => ({
                        label: `${t.lang || t.title || `Track ${t.index + 1}`} · ${t.codec ?? '?'}${t.channels ? ` · ${t.channels}ch` : ''}`,
                        selected: audioIdx === t.index,
                        onClick: () => selectAudio(t.index),
                      })),
                    ]}
                  />
                )}
              </div>

              {/* intro skip markers */}
              <div className="relative">
                <button
                  className={`ctrl-btn ${skips?.intro_start != null ? 'active' : ''}`}
                  onClick={e => { e.stopPropagation(); setSubMenu(false); setAudioMenu(false); setSkipMenu(v => !v); }}
                  aria-label="Intro skip"
                >
                  <SkipForward size={18} />
                </button>
                {skipMenu && (
                  <Menu
                    onClose={() => setSkipMenu(false)}
                    title="Intro skip"
                    items={[
                      { label: 'Set intro start here', onClick: () => setMarker('start') },
                      { label: 'Set intro end here', onClick: () => setMarker('end') },
                      { label: 'Clear markers', onClick: clearMarkers },
                    ]}
                  />
                )}
              </div>

              <button className="ctrl-btn" onClick={e => { e.stopPropagation(); toggleFullscreen(); }} aria-label="Fullscreen">
                {fullscreen ? <Minimize size={18} /> : <Maximize size={18} />}
              </button>
            </div>
          </div>
        </div>
      </div>

      {activeMenu && (
        <div className="absolute inset-0 z-20" onClick={e => { e.stopPropagation(); closeMenus(); }} />
      )}
    </div>
  );
}

// Menu: a small popup list of actions, positioned above the control bar.
function Menu({
  title,
  items,
  onClose,
}: {
  title: string;
  items: { label: string; selected?: boolean; onClick: () => void }[];
  onClose: () => void;
}) {
  return (
    <div
      className="menu-pop ctrl-area absolute bottom-12 right-0 z-30"
      onClick={e => e.stopPropagation()}
    >
      <p className="border-b border-hairline px-3 py-1.5 font-mono text-[10px] uppercase tracking-[0.12em] text-ink-muted">
        {title}
      </p>
      {items.map((it, i) => (
        <button
          key={i}
          className={`menu-item ${it.selected ? 'selected' : ''}`}
          onClick={() => {
            it.onClick();
            onClose();
          }}
        >
          <span className="truncate">{it.label}</span>
          {it.selected && <span className="text-seal">✓</span>}
        </button>
      ))}
    </div>
  );
}

function formatTime(s: number): string {
  if (!isFinite(s) || s < 0) return '0:00';
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = Math.floor(s % 60);
  if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${String(sec).padStart(2, '0')}`;
  return `${m}:${String(sec).padStart(2, '0')}`;
}
// ensureVtt makes subtitle text browser-renderable: anything that isn't
// WebVTT but looks like SRT (numbered cues with "-->" timings) is
// converted; commas in timing lines become dots.
function ensureVtt(text: string): string {
  const trimmed = text.trimStart();
  if (trimmed.startsWith('WEBVTT')) return text;
  if (!trimmed.includes('-->')) return text;
  const lines = text.replace(/\r\n?/g, '\n').split('\n');
  const out: string[] = ['WEBVTT', ''];
  for (const l of lines) {
    out.push(l.includes('-->') ? l.replace(/,/g, '.') : l);
  }
  return out.join('\n');
}
