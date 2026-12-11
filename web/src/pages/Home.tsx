// Home: continue-watching row (resolved from history keys) + the local
// library grid.

import { useEffect, useState } from 'preact/compat';
import { Library, MonitorPlay, RefreshCw, Bookmark } from 'lucide-preact';
import { api, type HistoryEntry, type LibraryItem, type Meta, type MyListItem } from '../api';
import { navigate } from '../router';
import { CardGrid, type CardData, type CardAction } from '../components/MediaCard';
import { toast } from '../components/Toast';

export function Home() {
  const [library, setLibrary] = useState<LibraryItem[] | null>(null);
  const [continueWatching, setContinue] = useState<CardData[]>([]);
  const [scanning, setScanning] = useState(false);
  const [myList, setMyList] = useState<MyListItem[]>([]);

  const load = () => {
    api.getLibrary().then(setLibrary).catch(e => toast('error', e.message));
    loadContinue();
    api.getMyList().then(setMyList).catch(() => {});
  };

  async function removeFromList(item: MyListItem) {
    try {
      await api.removeMyList(item.media_type, item.id);
      setMyList(l => l.filter(x => !(x.media_type === item.media_type && x.id === item.id)));
      toast('success', 'Removed from My List');
    } catch (e) {
      toast('error', (e as Error).message);
    }
  }

  // Resolve history keys into display cards. Local keys map onto library
  // items; stream keys ("stream:type:id") need a Cinemeta lookup for the
  // title/poster — cached per key for the session.
  const metaCache = new Map<string, Meta | null>();
  async function resolveEntry(h: HistoryEntry): Promise<CardData | null> {
    if (h.media_key.startsWith('local:')) {
      const id = Number(h.media_key.slice(6));
      const items = library ?? (await api.getLibrary().catch(() => []));
      const it = (items as LibraryItem[]).find(x => x.id === id);
      if (!it) return null;
      const href = `/watch?src=local&id=${it.id}&key=${encodeURIComponent(h.media_key)}&title=${encodeURIComponent(it.title)}`;
      return {
        href,
        title: it.title,
        subtitle: [it.year, it.quality].filter(Boolean).join(' · '),
        progress: h.duration > 0 ? h.position / h.duration : undefined,
        actions: [
          { label: 'Continue', primary: true, onClick: () => navigate(href) },
        ],
      };
    }
    // stream:{type}:{id} — episode ids look like "tt...:1:2". Cinemeta has
    // no episode meta (its redirect chain 404s), so resolve the parent
    // series and label the episode on the card; the card opens the title
    // page, where the stream is picked.
    const rest = h.media_key.slice('stream:'.length);
    const colon = rest.indexOf(':');
    if (colon < 0) return null;
    const type = rest.slice(0, colon);
    let id = rest.slice(colon + 1);
    let epLabel = '';
    const ec = id.indexOf(':');
    if (ec > 0) {
      const parts = id.slice(ec + 1).split(':');
      const se = Number(parts[0]), ee = Number(parts[1]);
      if (se > 0 && ee > 0) {
        epLabel = `S${String(se).padStart(2, '0')}E${String(ee).padStart(2, '0')}`;
      }
      id = id.slice(0, ec);
    }
    let meta = metaCache.get(id);
    if (meta === undefined) {
      meta = await api.getMeta(type, id).catch(() => null);
      metaCache.set(id, meta);
    }
    if (!meta) return null;
    // Action buttons: "Continue" resumes the exact torrent when history
    // recorded one. (Stream browsing stays one card-click away via the
    // title page, so no separate button for it.)
    const actions: CardAction[] = [];
    const srcHash = h.src_hash;
    if (srcHash) {
      actions.push({
        label: 'Continue',
        primary: true,
        onClick: () =>
          navigate(
            `/watch?src=stream&hash=${encodeURIComponent(srcHash)}&idx=${h.src_idx ?? 0}` +
              `&key=${encodeURIComponent(h.media_key)}&title=${encodeURIComponent(meta.name)}`,
          ),
      });
    }
    return {
      href: `/title/${encodeURIComponent(type)}/${encodeURIComponent(id)}`,
      title: meta.name,
      poster: meta.poster,
      subtitle: [String(meta.year ?? ''), epLabel].filter(Boolean).join(' · '),
      progress: h.duration > 0 ? h.position / h.duration : undefined,
      actions,
    };
  }

  async function loadContinue() {
    const entries = await api.continueWatching().catch(() => [] as HistoryEntry[]);
    // Episode keys (stream:series:tt…:S:E) collapse to one card per series:
    // the most recently watched episode represents the show.
    const byGroup = new Map<string, HistoryEntry>();
    for (const h of entries) {
      let groupKey = h.media_key;
      const rest = h.media_key.startsWith('stream:') ? h.media_key.slice(7) : '';
      const colon = rest.indexOf(':');
      if (colon > 0) {
        const type = rest.slice(0, colon);
        const id = rest.slice(colon + 1);
        const ec = id.indexOf(':');
        if (ec > 0 && (type === 'series' || type === 'movie')) {
          groupKey = `stream:${type}:${id.slice(0, ec)}`;
        }
      }
      const existing = byGroup.get(groupKey);
      if (!existing || (h.updated_at ?? '') > (existing.updated_at ?? '')) {
        byGroup.set(groupKey, h);
      }
    }
    const cards = await Promise.all([...byGroup.values()].map(resolveEntry));
    setContinue(cards.filter(Boolean) as CardData[]);
  }

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  async function scan() {
    setScanning(true);
    try {
      const r = await api.scanLibrary();
      toast('success', `Scan complete — ${r.indexed} files indexed`);
      load();
    } catch (e) {
      toast('error', (e as Error).message);
    } finally {
      setScanning(false);
    }
  }

  const libCards: CardData[] = (library ?? []).map(it => ({
    href: `/watch?src=local&id=${it.id}&key=${encodeURIComponent('local:' + it.id)}&title=${encodeURIComponent(it.title)}`,
    title: it.title,
    subtitle: [it.year, it.quality, it.episode ? `S${it.season}E${it.episode}` : '']
      .filter(Boolean)
      .join(' · '),
    progress: it.watched && it.watched > 0 ? it.watched : undefined,
  }));

  return (
    <div className="mx-auto max-w-7xl px-5 py-6">
      {continueWatching.length > 0 && (
        <section className="mb-8">
          <h2 className="mb-3 flex items-center gap-2 text-[13px] font-semibold uppercase tracking-[0.12em] text-ink-muted">
            <MonitorPlay size={14} className="text-seal" /> Continue watching
          </h2>
          <CardGrid items={continueWatching} />
        </section>
      )}

      {myList.length > 0 && (
        <section className="mb-8">
          <h2 className="mb-3 flex items-center gap-2 text-[13px] font-semibold uppercase tracking-[0.12em] text-ink-muted">
            <Bookmark size={14} className="text-seal" /> My List
          </h2>
          <CardGrid
            items={myList.map(it => ({
              href: `/title/${encodeURIComponent(it.media_type)}/${encodeURIComponent(it.id)}`,
              title: it.title,
              poster: it.poster,
              subtitle: String(it.year ?? ''),
              onRemove: () => removeFromList(it),
            }))}
          />
        </section>
      )}

      <section>
        <div className="mb-3 flex items-center justify-between">
          <h2 className="flex items-center gap-2 text-[13px] font-semibold uppercase tracking-[0.12em] text-ink-muted">
            <Library size={14} className="text-seal" /> Library
            {library && (
              <span className="chip bg-seal/10 text-seal">{library.length}</span>
            )}
          </h2>
          <div className="flex gap-2">
            <button
              className="chip border border-hairline bg-paper-card text-ink-muted transition-colors duration-fast hover:text-ink"
              onClick={load}
              title="Reload"
            >
              <RefreshCw size={11} />
            </button>
            <button
              className="chip bg-seal text-on-seal transition-opacity duration-fast hover:opacity-90 disabled:opacity-50"
              onClick={scan}
              disabled={scanning}
            >
              {scanning ? 'Scanning…' : 'Scan folders'}
            </button>
          </div>
        </div>
        {library === null ? (
          <div className="flex gap-2 py-8">
            <span className="loading-dot" />
            <span className="loading-dot" />
            <span className="loading-dot" />
          </div>
        ) : libCards.length === 0 ? (
          <div className="rounded-lg border border-dashed border-hairline p-8 text-center text-[13px] text-ink-muted">
            No media indexed yet. Add library folders in{' '}
            <button className="text-seal underline" onClick={() => navigate('/settings')}>
              Settings
            </button>
            , then scan. Or use Search to stream from torrents.
          </div>
        ) : (
          <CardGrid items={libCards} />
        )}
      </section>
    </div>
  );
}