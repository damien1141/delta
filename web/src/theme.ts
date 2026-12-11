// Theme state: light/dark mode plus custom variable overrides (the
// "custom themes" feature). The palette lives in CSS variables (styles.css),
// so a theme is just {mode, vars} — mode flips data-theme, vars are written
// as inline styles on <html> and win over the stylesheet.
//
// Persistence: the server is the source of truth (GET/PUT /api/theme, stored
// in SQLite); localStorage is the pre-paint cache so a reload never flashes
// the wrong palette.

import { api, type ThemeState as ServerTheme } from './api';

export type ThemeMode = 'light' | 'dark';

export interface ThemeState {
  mode: ThemeMode;
  // CSS variable overrides as "R G B" channel triples, e.g.
  // { '--seal': '122 88 186' }.
  vars: Record<string, string>;
}

const STORAGE_KEY = 'delta-theme';
const DEFAULT_VARS = ['--seal', '--seal-hover', '--cinnabar', '--moss'];

let state: ThemeState = { mode: 'light', vars: {} };
const listeners = new Set<() => void>();

function systemMode(): ThemeMode {
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function cache(s: ThemeState) {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(s));
  } catch {
    // private mode — the in-memory state still works for this tab
  }
}

function apply(s: ThemeState) {
  document.documentElement.dataset.theme = s.mode;
  for (const v of DEFAULT_VARS) {
    const val = s.vars[v];
    if (val) document.documentElement.style.setProperty(v, val);
    else document.documentElement.style.removeProperty(v);
  }
}

export function initTheme(): ThemeState {
  // Local cache for the first paint; the server value replaces it below.
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw) {
      const parsed = JSON.parse(raw) as ThemeState;
      if (parsed && (parsed.mode === 'light' || parsed.mode === 'dark')) {
        state = { mode: parsed.mode, vars: parsed.vars ?? {} };
        apply(state);
      }
    }
  } catch {
    // fall through to system
  }
  if (!localStorage.getItem(STORAGE_KEY)) {
    state = { mode: systemMode(), vars: {} };
    apply(state);
  }
  // Server theme wins once it arrives (other browsers may have changed it).
  api.getTheme()
    .then((t: ServerTheme | null) => {
      if (t && (t.mode === 'light' || t.mode === 'dark')) {
        state = { mode: t.mode, vars: t.vars ?? {} };
        apply(state);
        cache(state);
        notify();
      }
    })
    .catch(() => {
      // server unreachable (vite dev without backend) — keep local state
    });
  return state;
}

function notify() {
  listeners.forEach(fn => fn());
}

export function getThemeState(): ThemeState {
  return state;
}

export function setMode(mode: ThemeMode) {
  state = { ...state, mode };
  apply(state);
  cache(state);
  notify();
  api.setTheme(state).catch(() => {});
}

export function setVar(name: string, rgbTriple: string) {
  const vars = { ...state.vars };
  if (rgbTriple) vars[name] = rgbTriple;
  else delete vars[name];
  state = { ...state, vars };
  apply(state);
  cache(state);
  notify();
  api.setTheme(state).catch(() => {});
}

export function resetTheme() {
  state = { mode: systemMode(), vars: {} };
  apply(state);
  cache(state);
  notify();
  api.setTheme(state).catch(() => {});
}

export function subscribe(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}