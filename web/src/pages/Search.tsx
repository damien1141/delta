// Search: Cinemeta-backed title search with a movie/series toggle.

import { useEffect, useRef, useState } from 'preact/compat';
import { Search as SearchIcon, Film, Tv } from 'lucide-preact';
import { api, type Meta } from '../api';
import { navigate, useRoute } from '../router';
import { CardGrid, type CardData } from '../components/MediaCard';
import { toast } from '../components/Toast';

export function SearchPage() {
  const route = useRoute();
  const initialQ = route.query.get('q') ?? '';
  const [q, setQ] = useState(initialQ);
  const [type, setType] = useState<'movie' | 'series'>('movie');
  const [results, setResults] = useState<Meta[] | null>(null);
  const [searching, setSearching] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const debounceRef = useRef<number>(0);

  useEffect(() => {
    inputRef.current?.focus();
  }, []);

  useEffect(() => {
    if (!q.trim()) {
      setResults(null);
      return;
    }
    window.clearTimeout(debounceRef.current);
    debounceRef.current = window.setTimeout(async () => {
      setSearching(true);
      try {
        const r = await api.search(type, q.trim());
        setResults(r);
      } catch (e) {
        toast('error', (e as Error).message);
        setResults([]);
      } finally {
        setSearching(false);
      }
    }, 350);
    return () => window.clearTimeout(debounceRef.current);
  }, [q, type]);

  const cards: CardData[] = (results ?? []).map(m => ({
    href: `/title/${m.type || type}/${encodeURIComponent(m.id)}`,
    title: m.name,
    subtitle: [String(m.year ?? ''), m.genres?.slice(0, 2).join(', ')]
      .filter(Boolean)
      .join(' · '),
    poster: m.poster,
  }));

  return (
    <div className="mx-auto max-w-7xl px-5 py-6">
      <div className="mb-6 flex items-center gap-3">
        <div className="relative flex-1">
          <SearchIcon
            size={15}
            className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-ink-muted"
          />
          <input
            ref={inputRef}
            value={q}
            onChange={e => {
              setQ(e.currentTarget.value);
              navigate(`/search?type=${type}&q=${encodeURIComponent(e.currentTarget.value)}`, true);
            }}
            placeholder="Search movies and shows…"
            className="w-full rounded-lg border border-hairline bg-paper-card py-2.5 pl-9 pr-4 text-[14px] text-ink placeholder:text-ink-muted focus:border-seal/50"
            aria-label="Search"
          />
        </div>
        <div className="flex overflow-hidden rounded-lg border border-hairline">
          <button
            className={`flex items-center gap-1.5 px-3 py-2 text-[12px] transition-colors duration-fast ${
              type === 'movie' ? 'bg-seal text-on-seal' : 'bg-paper-card text-ink-muted hover:text-ink'
            }`}
            onClick={() => setType('movie')}
          >
            <Film size={13} /> Movies
          </button>
          <button
            className={`flex items-center gap-1.5 px-3 py-2 text-[12px] transition-colors duration-fast ${
              type === 'series' ? 'bg-seal text-on-seal' : 'bg-paper-card text-ink-muted hover:text-ink'
            }`}
            onClick={() => setType('series')}
          >
            <Tv size={13} /> Shows
          </button>
        </div>
      </div>

      {searching && (
        <div className="flex gap-2 py-8">
          <span className="loading-dot" />
          <span className="loading-dot" />
          <span className="loading-dot" />
        </div>
      )}

      {!searching && results !== null && results.length === 0 && (
        <p className="py-8 text-center text-[13px] text-ink-muted">
          {q.trim() ? 'No results.' : 'Type to search Cinemeta.'}
        </p>
      )}

      {!searching && results !== null && results.length > 0 && <CardGrid items={cards} />}
    </div>
  );
}