// Poster card used across Home/Search/Continue-watching grids.
//
// The title placeholder is always rendered underneath the poster image:
// if there's no poster URL, or the URL fails to load, the card degrades
// to the placeholder instead of going blank or showing a broken-image
// icon.

import { useState } from 'preact/compat';
import { X } from 'lucide-preact';
import { navigate } from '../router';

export interface CardAction {
  label: string;
  onClick: () => void;
  primary?: boolean;
}

export interface CardData {
  // Navigation target once clicked.
  href: string;
  title: string;
  subtitle?: string;
  poster?: string;
  progress?: number; // 0..1, renders a progress bar when present
  // When present, a remove affordance appears on hover (My List cards).
  onRemove?: () => void;
  // Action buttons rendered over the poster (Continue Watching cards).
  actions?: CardAction[];
}

export function MediaCard({ item }: { item: CardData }) {
  const [imgFailed, setImgFailed] = useState(false);
  const showImg = !!item.poster && !imgFailed;

  return (
    <div
      className="poster-card group aspect-[2/3] w-full"
      onClick={() => navigate(item.href)}
      role="link"
      tabIndex={0}
      onKeyDown={e => {
        if (e.key === 'Enter') navigate(item.href);
      }}
      aria-label={item.title}
    >
      {/* placeholder: always present under the poster */}
      <div className="absolute inset-0 flex items-center justify-center bg-paper-sunk p-3 text-center">
        <span className="font-serif text-sm text-ink-muted">{item.title}</span>
      </div>
      {showImg && (
        <img
          src={item.poster}
          alt=""
          loading="lazy"
          className="absolute inset-0 h-full w-full object-cover"
          onError={() => setImgFailed(true)}
        />
      )}
      <div className="poster-overlay">
        <p className="truncate text-[12px] font-medium text-white">{item.title}</p>
        {item.subtitle && (
          <p className="truncate text-[10px] text-white/70">{item.subtitle}</p>
        )}
        {item.progress !== undefined && item.progress > 0 && (
          <div className="progress-track mt-1.5">
            <div className="progress-fill" style={{ width: `${Math.min(100, item.progress * 100)}%` }} />
          </div>
        )}
        {item.actions && item.actions.length > 0 && (
          <div className="mt-1.5 flex flex-wrap gap-1">
            {item.actions.map(a => (
              <button
                key={a.label}
                className={`rounded px-1.5 py-0.5 text-[10px] font-medium transition-colors duration-fast ${
                  a.primary
                    ? 'bg-seal text-on-seal hover:bg-seal-hover'
                    : 'bg-white/15 text-white hover:bg-white/25'
                }`}
                onClick={e => {
                  e.stopPropagation();
                  a.onClick();
                }}
              >
                {a.label}
              </button>
            ))}
          </div>
        )}
      </div>
      {item.onRemove && (
        <button
          className="absolute right-1.5 top-1.5 hidden rounded-full bg-black/60 p-1 text-white/80 transition-colors duration-fast group-hover:block hover:bg-cinnabar hover:text-white"
          title="Remove from My List"
          aria-label="Remove from My List"
          onClick={e => {
            e.stopPropagation();
            item.onRemove?.();
          }}
        >
          <X size={12} />
        </button>
      )}
    </div>
  );
}

export function CardGrid({ items }: { items: CardData[] }) {
  return (
    <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-6 xl:grid-cols-8">
      {items.map((it, i) => (
        <MediaCard key={`${it.href}-${i}`} item={it} />
      ))}
    </div>
  );
}