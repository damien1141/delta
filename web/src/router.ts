// Minimal history-API router: parse the current location into a route,
// navigate by pushing state, and re-render subscribers on popstate.
//
// Routes used by Delta:
//   /                          home
//   /search?type=movie&q=...   browse/search results
//   /title/:type/:id           title detail (meta + streams + episodes)
//   /watch?...                 player
//   /settings                  settings (library, addons, appearance)

import { useMemo, useSyncExternalStore } from 'preact/compat';

export interface Route {
  path: string;
  query: URLSearchParams;
}

const listeners = new Set<() => void>();

function subscribe(cb: () => void): () => void {
  listeners.add(cb);
  return () => listeners.delete(cb);
}

function snapshot(): string {
  return window.location.pathname + window.location.search;
}

export function navigate(to: string, replace = false) {
  if (replace) {
    window.history.replaceState(null, '', to);
  } else {
    window.history.pushState(null, '', to);
  }
  listeners.forEach(fn => fn());
}

window.addEventListener('popstate', () => listeners.forEach(fn => fn()));

export function parseRoute(s: string): Route {
  const qIndex = s.indexOf('?');
  const path = qIndex < 0 ? s : s.slice(0, qIndex);
  const qs = qIndex < 0 ? '' : s.slice(qIndex + 1);
  return { path, query: new URLSearchParams(qs) };
}

export function useRoute(): Route {
  const snap = useSyncExternalStore(subscribe, snapshot);
  return useMemo(() => parseRoute(snap), [snap]);
}