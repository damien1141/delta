// Typed client for the Delta Go server API.

export interface LibraryItem {
  id: number;
  path: string;
  title: string;
  year?: number;
  media_type: 'movie' | 'series';
  season?: number;
  episode?: number;
  quality?: string;
  size?: number;
  added_at: string;
  watched?: number;
}

export interface CastMember {
  name: string;
  role?: string;
  photo?: string;
}

export interface Episode {
  id: string;
  title?: string;
  season?: number;
  episode?: number;
  thumbnail?: string;
  overview?: string;
  released?: string;
}

export interface Meta {
  id: string;
  type: string;
  name: string;
  year?: string | number;
  poster?: string;
  background?: string;
  logo?: string;
  imdbRating?: number;
  genres?: string[];
  runtime?: string;
  description?: string;
  cast?: CastMember[];
  videos?: Episode[];
}

export interface StreamResult {
  name: string;
  title: string;
  infoHash: string;
  fileIdx: number;
  size: number;
  seeders: number;
  url?: string;
}

export interface HistoryEntry {
  media_key: string;
  position: number;
  duration: number;
  completed?: number;
  updated_at?: string;
  src_hash?: string;
  src_idx?: number;
}

export interface Skips {
  media_key: string;
  intro_start?: number | null;
  intro_end?: number | null;
}

export interface TrackInfo {
  index: number;
  codec?: string;
  lang?: string;
  title?: string;
  channels?: number;
  kind: string;
}

export interface TracksResponse {
  duration?: number;
  audio: TrackInfo[];
  subs: TrackInfo[];
}

export interface TorrentFile {
  index: number;
  path: string;
  size: number;
}

export interface StreamFilter {
  exclude_resolutions: string[];
  exclude_tags: string[];
  min_seeders: number;
}

export interface Config {
  port: number;
  data_dir: string;
  library_paths: string[];
  torrentio_url: string;
  cinemeta_url: string;
  tmdb_api_key?: string;
  trackers: string[];
  stream_filter: StreamFilter;
}

export interface MyListItem {
  id: string;
  media_type: string;
  title: string;
  year?: number;
  poster?: string;
  added_at: string;
}

export interface Progress {
  found: boolean;
  completed: number;
  total: number;
}

export interface ThemeState {
  mode?: 'light' | 'dark';
  vars?: Record<string, string>;
}

async function req<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    ...init,
    headers: { 'Content-Type': 'application/json', ...(init?.headers ?? {}) },
  });
  if (!res.ok) {
    let msg = `${res.status} ${res.statusText}`;
    try {
      const body = (await res.json()) as { error?: string };
      if (body.error) msg = body.error;
    } catch {
      // non-JSON error body: keep the status text
    }
    if (res.status === 401) {
      // Session gone (or password mode and not logged in): let the app
      // swap in the login screen.
      window.dispatchEvent(new Event('delta:unauthorized'));
    }
    throw new Error(msg);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

export interface AuthStatus {
  enabled: boolean;
  authenticated: boolean;
}

export const api = {
  // auth
  authStatus: () => req<AuthStatus>('/api/auth/status'),
  login: (password: string) =>
    req<{ status: string }>('/api/login', { method: 'POST', body: JSON.stringify({ password }) }),
  logout: () => req<{ status: string }>('/api/logout', { method: 'POST' }),
  setPassword: (current: string, password: string) =>
    req<{ status: string }>('/api/auth/password', {
      method: 'POST',
      body: JSON.stringify({ current, password }),
    }),

  // config
  getConfig: () => req<Config>('/api/config'),
  putConfig: (patch: Partial<Config>) =>
    req<Config>('/api/config', { method: 'PUT', body: JSON.stringify(patch) }),

  // progress
  getProgress: (hash: string, fileIdx: number) => req<Progress>(`/api/progress/${hash}/${fileIdx}`),

  // watched status (episode indicators)
  getWatched: (type: string, id: string) => req<HistoryEntry[]>(`/api/watched/${type}/${encodeURIComponent(id)}`),

  // my list (streaming watchlist)
  getMyList: () => req<MyListItem[]>('/api/mylist'),
  addMyList: (item: { type: string; id: string; title: string; year?: number; poster?: string }) =>
    req<{ status: string }>('/api/mylist', { method: 'POST', body: JSON.stringify(item) }),
  removeMyList: (type: string, id: string) =>
    req<{ status: string }>(`/api/mylist/${type}/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  // library
  getLibrary: () => req<LibraryItem[]>('/api/library'),
  scanLibrary: () => req<{ indexed: number }>('/api/library/scan', { method: 'POST' }),
  deleteLibraryItem: (id: number) =>
    req<void>(`/api/library/${id}`, { method: 'DELETE' }),
  localStreamUrl: (id: number) => `/api/local/${id}`,

  // metadata
  search: (type: string, query: string) =>
    req<Meta[]>(`/api/search/${encodeURIComponent(type)}/${encodeURIComponent(query)}`),
  getMeta: (type: string, id: string) =>
    req<Meta>(`/api/meta/${encodeURIComponent(type)}/${encodeURIComponent(id)}`),

  // streams
  getStreams: (type: string, id: string) =>
    req<StreamResult[]>(`/api/streams/${encodeURIComponent(type)}/${encodeURIComponent(id)}`),
  streamUrl: (hash: string, fileIdx: number) => `/api/stream/${hash}/${fileIdx}`,
  remuxUrl: (hash: string, fileIdx: number, audioIdx: number) =>
    `/api/remux/${hash}/${fileIdx}?audio=${audioIdx}`,
  getTorrentFiles: (hash: string) => req<{ files: TorrentFile[] }>(`/api/files/${hash}`),
  subFileUrl: (hash: string, fileIdx: number) => `/api/subfile/${hash}/${fileIdx}`,
  getTracks: (hash: string, fileIdx: number) =>
    req<TracksResponse>(`/api/tracks/${hash}/${fileIdx}`),
  getTracksRaw: (url: string) => req<TracksResponse>(url),
  extractSubUrl: (hash: string, fileIdx: number, track: number) =>
    `/api/subs/${hash}/${fileIdx}?track=${track}`,

  // history
  getHistory: (key: string) => req<HistoryEntry>(`/api/history/${encodeURIComponent(key)}`),
  continueWatching: () => req<HistoryEntry[]>('/api/history/continue'),
  putHistory: (media_key: string, position: number, duration: number, src?: { hash: string; idx: number }) =>
    req<void>('/api/history', {
      method: 'PUT',
      body: JSON.stringify({
        media_key,
        position,
        duration,
        ...(src ? { src_hash: src.hash, src_idx: src.idx } : {}),
      }),
    }),
  deleteHistory: (key: string) =>
    req<void>(`/api/history/${encodeURIComponent(key)}`, { method: 'DELETE' }),

  // skips
  getSkips: (key: string) => req<Skips>(`/api/skips/${encodeURIComponent(key)}`),
  putSkips: (key: string, intro_start: number | null, intro_end: number | null) =>
    req<void>(`/api/skips/${encodeURIComponent(key)}`, {
      method: 'PUT',
      body: JSON.stringify({ intro_start, intro_end }),
    }),

  // theme
  getTheme: () => req<ThemeState>('/api/theme'),
  setTheme: (t: ThemeState) =>
    req<void>('/api/theme', { method: 'PUT', body: JSON.stringify(t) }),

  // status
  getStatus: () => req<{ ffmpeg: boolean; version: string }>('/api/status'),
};