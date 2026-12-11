// Title detail: hero backdrop, poster, rating, genres, cast, description,
// and (for series) the episode list. "Find streams" opens the Torrentio
// stream picker; picking a stream navigates to the player.

import { useEffect, useState } from 'preact/compat';
import {
  Star, Clock, Users, Play, Download, ChevronLeft, Loader2, Bookmark, BookmarkCheck, Check,
} from 'lucide-preact';
import { api, type HistoryEntry, type Meta, type StreamResult } from '../api';
import { navigate, useRoute } from '../router';
import { Modal } from '../components/Modal';
import { toast } from '../components/Toast';

export function Detail() {
  const route = useRoute();
  // /title/{type}/{id} — id may itself contain colons (episode ids).
  const rest = route.path.slice('/title/'.length);
  const slash = rest.indexOf('/');
  const type = slash < 0 ? 'movie' : rest.slice(0, slash);
  const id = slash < 0 ? rest : rest.slice(slash + 1);

  const [meta, setMeta] = useState<Meta | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pickerFor, setPickerFor] = useState<{ type: string; id: string; label: string } | null>(null);

  // my-list membership (streaming watchlist)
  const decodedId = decodeURIComponent(id);
  const [inList, setInList] = useState<boolean | null>(null);
  useEffect(() => {
    api
      .getMyList()
      .then(l => setInList(l.some(x => x.media_type === type && x.id === decodedId)))
      .catch(() => setInList(false));
  }, [type, decodedId]);

  async function toggleList() {
    if (!meta || inList === null) return;
    try {
      if (inList) {
        await api.removeMyList(type, decodedId);
        setInList(false);
        toast('success', 'Removed from My List');
      } else {
        await api.addMyList({
          type,
          id: decodedId,
          title: meta.name,
          year: Number(meta.year) || undefined,
          poster: meta.poster,
        });
        setInList(true);
        toast('success', 'Added to My List');
      }
    } catch (e) {
      toast('error', (e as Error).message);
    }
  }

  useEffect(() => {
    setMeta(null);
    setError(null);
    api
      .getMeta(type, decodeURIComponent(id))
      .then(setMeta)
      .catch(e => setError((e as Error).message));
  }, [type, id]);

  // watched status per episode (series): key "S:E" -> history entry
  const [watched, setWatched] = useState<Map<string, HistoryEntry>>(new Map());
  useEffect(() => {
    if (type !== 'series') return;
    let live = true;
    api
      .getWatched('series', decodeURIComponent(id))
      .then(entries => {
        if (!live) return;
        const m = new Map<string, HistoryEntry>();
        for (const h of entries) {
          // key: stream:series:{baseId}:{season}:{episode}
          const rest = h.media_key.slice('stream:series:'.length);
          const parts = rest.split(':');
          if (parts.length >= 3) {
            m.set(`${parts[parts.length - 2]}:${parts[parts.length - 1]}`, h);
          }
        }
        setWatched(m);
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [type, id]);

  if (error) {
    return (
      <div className="p-8 text-center text-[13px] text-cinnabar">
        {error}
        <button className="ml-3 text-seal underline" onClick={() => navigate('/')}>
          Home
        </button>
      </div>
    );
  }
  if (!meta) {
    return (
      <div className="flex gap-2 p-8">
        <span className="loading-dot" />
        <span className="loading-dot" />
        <span className="loading-dot" />
      </div>
    );
  }

  const year = String(meta.year ?? '');
  const mediaKey = (t: string, i: string) => `stream:${t}:${i}`;

  return (
    <div className="animate-fade-in">
      {/* hero */}
      <div className="relative">
        {meta.background && (
          <div
            className="absolute inset-0 h-[420px] bg-cover bg-center opacity-40"
            style={{
              backgroundImage: `url(${meta.background})`,
              maskImage: 'linear-gradient(to bottom, black 55%, transparent)',
              WebkitMaskImage: 'linear-gradient(to bottom, black 55%, transparent)',
            }}
            aria-hidden
          />
        )}
        <div className="relative mx-auto flex max-w-6xl gap-6 px-5 pb-8 pt-10">
          <button
            className="absolute left-2 top-2 flex items-center gap-1 text-[12px] text-ink-muted transition-colors duration-fast hover:text-ink"
            onClick={() => window.history.back()}
          >
            <ChevronLeft size={14} /> Back
          </button>
          {meta.poster && (
            <img
              src={meta.poster}
              alt=""
              className="h-[300px] w-[200px] shrink-0 rounded-lg border border-hairline object-cover shadow-xl"
            />
          )}
          <div className="min-w-0 flex-1 pt-8">
            <div className="flex items-start justify-between gap-4">
              <h1 className="font-serif text-3xl font-semibold text-ink">{meta.name}</h1>
              <button
                onClick={toggleList}
                disabled={inList === null}
                title={inList ? 'Remove from My List' : 'Add to My List'}
                className={`mt-1 shrink-0 rounded-lg border p-2 transition-colors duration-fast ${
                  inList
                    ? 'border-seal/50 bg-seal/10 text-seal'
                    : 'border-hairline text-ink-muted hover:text-ink'
                }`}
              >
                {inList ? <BookmarkCheck size={16} /> : <Bookmark size={16} />}
              </button>
            </div>
            <div className="mt-2 flex flex-wrap items-center gap-2 text-[12px] text-ink-muted">
              {year && <span>{year}</span>}
              {meta.imdbRating ? (
                <span className="chip bg-seal/10 text-seal">
                  <Star size={11} /> {meta.imdbRating.toFixed(1)}
                </span>
              ) : null}
              {meta.runtime && (
                <span className="chip bg-paper-sunk text-ink-light">
                  <Clock size={11} /> {meta.runtime.replace(' min', '')}m
                </span>
              )}
              {meta.genres?.map(g => (
                <span key={g} className="chip border border-hairline text-ink-light">
                  {g}
                </span>
              ))}
            </div>

            <p className="mt-4 max-w-2xl text-[13.5px] leading-relaxed text-ink-light">
              {meta.description}
            </p>

            <div className="mt-5 flex gap-2">
              {type === 'movie' ? (
                <button
                  className="flex items-center gap-2 rounded-lg bg-seal px-4 py-2 text-[13px] font-medium text-on-seal transition-colors duration-fast hover:bg-seal-hover"
                  onClick={() =>
                    setPickerFor({ type, id: decodeURIComponent(id), label: meta.name })
                  }
                >
                  <Play size={15} /> Watch
                </button>
              ) : (
                <span className="chip bg-paper-sunk text-ink-muted">
                  Pick an episode below to stream
                </span>
              )}
            </div>
          </div>
        </div>
      </div>

      <div className="mx-auto max-w-6xl px-5 pb-10">
        {/* cast */}
        {meta.cast && meta.cast.length > 0 && (
          <section className="mb-8">
            <h2 className="mb-3 flex items-center gap-2 text-[13px] font-semibold uppercase tracking-[0.12em] text-ink-muted">
              <Users size={14} className="text-seal" /> Cast
            </h2>
            <div className="flex gap-3 overflow-x-auto pb-2">
              {meta.cast.slice(0, 14).map((c, i) => (
                <div key={`${c.name}-${i}`} className="w-24 shrink-0 text-center">
                  {c.photo ? (
                    <img
                      src={c.photo}
                      alt={c.name}
                      loading="lazy"
                      className="mx-auto h-24 w-24 rounded-full border border-hairline object-cover"
                    />
                  ) : (
                    <div className="mx-auto flex h-24 w-24 items-center justify-center rounded-full border border-hairline bg-paper-sunk text-ink-muted">
                      <Users size={20} />
                    </div>
                  )}
                  <p className="mt-1.5 truncate text-[11px] font-medium text-ink">{c.name}</p>
                  {c.role && <p className="truncate text-[10px] text-ink-muted">{c.role}</p>}
                </div>
              ))}
            </div>
          </section>
        )}

        {/* episodes */}
        {type === 'series' && meta.videos && meta.videos.length > 0 && (
          <section>
            <h2 className="mb-3 text-[13px] font-semibold uppercase tracking-[0.12em] text-ink-muted">
              Episodes
            </h2>
            <div className="flex flex-col gap-1.5">
              {meta.videos
                .filter(v => v.season && v.season > 0)
                .map(v => (
                  <button
                    key={v.id}
                    className="flex items-center gap-3 rounded-lg border border-hairline/60 bg-paper-card/60 p-2.5 text-left transition-colors duration-fast hover:border-seal/40 hover:bg-paper-card"
                    onClick={() =>
                      setPickerFor({
                        type: 'series',
                        id: v.id,
                        label: `${meta.name} — S${v.season}E${v.episode}${v.title ? ` · ${v.title}` : ''}`,
                      })
                    }
                  >
                    {v.thumbnail ? (
                      <img
                        src={v.thumbnail}
                        alt=""
                        loading="lazy"
                        className="h-14 w-24 shrink-0 rounded object-cover"
                      />
                    ) : (
                      <div className="flex h-14 w-24 shrink-0 items-center justify-center rounded bg-paper-sunk">
                        <Play size={16} className="text-ink-muted" />
                      </div>
                    )}
                    <div className="min-w-0 flex-1">
                      <p className="truncate text-[13px] font-medium text-ink">
                        S{String(v.season).padStart(2, '0')}E{String(v.episode).padStart(2, '0')}
                        {v.title ? ` — ${v.title}` : ''}
                      </p>
                      {v.overview && (
                        <p className="mt-0.5 line-clamp-2 text-[11.5px] text-ink-muted">
                          {v.overview}
                        </p>
                      )}
                      {(() => {
                        const h = watched.get(`${v.season}:${v.episode}`);
                        if (!h) return null;
                        const frac = h.duration > 0 ? Math.min(1, h.position / h.duration) : 0;
                        const done = h.completed === 1 || frac >= 0.9;
                        return done ? (
                          <p className="mt-1 flex items-center gap-1 text-[10.5px] font-medium text-moss">
                            <Check size={11} /> Watched
                          </p>
                        ) : frac > 0.02 ? (
                          <div className="mt-1 flex items-center gap-2">
                            <div className="progress-track h-1 w-24">
                              <div className="progress-fill" style={{ width: `${frac * 100}%` }} />
                            </div>
                            <span className="font-mono text-[10px] text-ink-muted">
                              {Math.round(frac * 100)}%
                            </span>
                          </div>
                        ) : null;
                      })()}
                    </div>
                    {watched.get(`${v.season}:${v.episode}`)?.completed === 1 ? (
                      <Check size={15} className="shrink-0 text-moss" />
                    ) : (
                      <Play size={15} className="shrink-0 text-seal" />
                    )}
                  </button>
                ))}
            </div>
          </section>
        )}
      </div>

      {pickerFor && (
        <StreamPicker
          type={pickerFor.type}
          id={pickerFor.id}
          label={pickerFor.label}
          onClose={() => setPickerFor(null)}
          onPlay={(s, label) => {
            setPickerFor(null);
            const key = mediaKey(pickerFor.type, pickerFor.id);
            navigate(
              `/watch?src=stream&hash=${encodeURIComponent(s.infoHash)}&idx=${s.fileIdx}&key=${encodeURIComponent(key)}&title=${encodeURIComponent(label)}`,
            );
          }}
        />
      )}
    </div>
  );
}

// StreamPicker lists Torrentio results for one title and lets the user pick
// one to play.
function StreamPicker({
  type,
  id,
  label,
  onClose,
  onPlay,
}: {
  type: string;
  id: string;
  label: string;
  onClose: () => void;
  onPlay: (s: StreamResult, label: string) => void;
}) {
  const [streams, setStreams] = useState<StreamResult[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    api
      .getStreams(type, id)
      .then(setStreams)
      .catch(e => setError((e as Error).message));
  }, [type, id]);

  return (
    <Modal title={`Streams — ${label}`} onClose={onClose} wide>
      {error && <p className="text-[13px] text-cinnabar">{error}</p>}
      {!error && streams === null && (
        <div className="flex items-center gap-2 py-6 text-[13px] text-ink-muted">
          <Loader2 size={14} className="animate-spin text-seal" /> Querying Torrentio…
        </div>
      )}
      {streams !== null && streams.length === 0 && (
        <p className="py-6 text-center text-[13px] text-ink-muted">
          No streams found. Check the Torrentio URL in Settings (the public
          instance may need configuration), or try another title.
        </p>
      )}
      {streams && streams.length > 0 && (
        <div className="flex flex-col gap-1.5">
          {streams.map((s, i) => (
            <StreamRow key={`${s.infoHash}-${s.fileIdx}-${i}`} stream={s} onPlay={() => onPlay(s, label)} />
          ))}
        </div>
      )}
    </Modal>
  );
}

function formatSize(bytes: number): string {
  if (!bytes) return '?';
  const gb = bytes / 1e9;
  if (gb >= 1) return `${gb.toFixed(1)} GB`;
  return `${(bytes / 1e6).toFixed(0)} MB`;
}

// Torrentio release titles pack their metadata into the name:
//   "Release.Name.S01E01.1080p... 👤 42 💾 3.76 GB ⚙️ provider 🇬🇧 / 🇮🇹"
// Split that apart so the release name reads cleanly and the numbers get
// their own chips instead of a stale duplicate seeder column.
interface ParsedTitle {
  name: string;
  size?: string;
  seeders?: number;
  provider?: string;
}

function parseStreamTitle(raw: string): ParsedTitle {
  const emojiAt = raw.search(/👤|💾|⚙️/);
  if (emojiAt < 0) {
    return { name: raw.replace(/[._]/g, ' ').trim() };
  }
  const name = raw.slice(0, emojiAt).replace(/[._]/g, ' ').trim();
  const tail = raw.slice(emojiAt);
  const out: ParsedTitle = { name: name || raw };
  const size = tail.match(/💾\s*([^\s⚙👤]+)/);
  if (size) out.size = size[1];
  const seeds = tail.match(/👤\s*(\d+)/);
  if (seeds) out.seeders = Number(seeds[1]);
  const provider = tail.match(/⚙️\s*([^\s👤💾]+)/);
  if (provider) out.provider = provider[1];
  return out;
}

function StreamRow({ stream, onPlay }: { stream: StreamResult; onPlay: () => void }) {
  const p = parseStreamTitle(stream.title);
  const seeds = p.seeders ?? stream.seeders;
  return (
    <button
      className="flex items-center gap-3 rounded-lg border border-hairline/60 bg-paper p-2.5 text-left transition-colors duration-fast hover:border-seal/40"
      onClick={onPlay}
    >
      <Download size={15} className="shrink-0 text-seal" />
      <div className="min-w-0 flex-1">
        <p className="line-clamp-2 text-[12.5px] font-medium leading-snug text-ink">{p.name}</p>
        <p className="mt-1 flex flex-wrap items-center gap-1.5">
          {(p.size ?? (stream.size ? formatSize(stream.size) : undefined)) && (
            <span className="chip border border-hairline font-mono text-[10px] text-ink-muted">
              {p.size ?? formatSize(stream.size)}
            </span>
          )}
          {seeds !== undefined && (
            <span
              className={`chip font-mono text-[10px] ${
                seeds > 10
                  ? 'bg-moss/10 text-moss'
                  : seeds > 0
                    ? 'bg-paper-sunk text-ink-muted'
                    : 'bg-cinnabar/10 text-cinnabar'
              }`}
            >
              {seeds} seeds
            </span>
          )}
          {p.provider && (
            <span className="chip max-w-[12rem] truncate border border-hairline text-[10px] text-ink-muted">
              {p.provider}
            </span>
          )}
        </p>
      </div>
      <Play size={14} className="shrink-0 text-ink-muted" />
    </button>
  );
}