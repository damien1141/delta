// Settings: library folders + scan, addon endpoints, appearance (light/dark
// + custom accent colors persisted server-side), and server status.

import { useEffect, useState } from 'preact/compat';
import { type ComponentChildren } from 'preact';
import {
  FolderOpen, RefreshCw, Palette, Sun, Moon, RotateCcw, Server, Check, Filter, Lock, LogOut,
} from 'lucide-preact';
import { api, type Config, type StreamFilter } from '../api';
import { toast } from '../components/Toast';
import {
  getThemeState, setMode, setVar, resetTheme, subscribe, type ThemeState,
} from '../theme';

export function SettingsPage() {
  const [cfg, setCfg] = useState<Config | null>(null);
  const [libPaths, setLibPaths] = useState('');
  const [saving, setSaving] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [status, setStatus] = useState<{ ffmpeg: boolean; version: string } | null>(null);
  const [theme, setThemeState] = useState<ThemeState>(getThemeState());
  const [filter, setFilter] = useState<StreamFilter>({ exclude_resolutions: [], exclude_tags: [], min_seeders: 1 });
  const [customTag, setCustomTag] = useState('');
  const [savingFilter, setSavingFilter] = useState(false);
  const [authEnabled, setAuthEnabled] = useState(false);
  const [curPw, setCurPw] = useState('');
  const [newPw, setNewPw] = useState('');
  const [confirmPw, setConfirmPw] = useState('');
  const [savingPw, setSavingPw] = useState(false);
  const [pwError, setPwError] = useState<string | null>(null);

  useEffect(() => {
    api.getConfig().then(c => {
      setCfg(c);
      setLibPaths((c.library_paths ?? []).join('\n'));
      if (c.stream_filter) {
        // Older configs may carry null arrays (Go nil slices marshal to
        // null) — normalize before they reach the render.
        setFilter({
          exclude_resolutions: c.stream_filter.exclude_resolutions ?? [],
          exclude_tags: c.stream_filter.exclude_tags ?? [],
          min_seeders: c.stream_filter.min_seeders ?? 0,
        });
      }
    }).catch(e => toast('error', (e as Error).message));
    api.getStatus().then(setStatus).catch(() => {});
    api.authStatus().then(st => setAuthEnabled(st.enabled)).catch(() => {});
    return subscribe(() => setThemeState(getThemeState()));
  }, []);

  async function saveConfig() {
    if (!cfg) return;
    setSaving(true);
    try {
      const updated = await api.putConfig({
        library_paths: libPaths.split('\n').map(s => s.trim()).filter(Boolean),
        torrentio_url: cfg.torrentio_url,
        cinemeta_url: cfg.cinemeta_url,
      });
      setCfg(updated);
      toast('success', 'Settings saved');
    } catch (e) {
      toast('error', (e as Error).message);
    } finally {
      setSaving(false);
    }
  }

  async function saveAddons(torrentio: string, cinemeta: string) {
    setSaving(true);
    try {
      const updated = await api.putConfig({ torrentio_url: torrentio, cinemeta_url: cinemeta });
      setCfg(updated);
      toast('success', 'Addon endpoints saved');
    } catch (e) {
      toast('error', (e as Error).message);
    } finally {
      setSaving(false);
    }
  }

  async function saveFilter() {
    setSavingFilter(true);
    try {
      const updated = await api.putConfig({ stream_filter: filter });
      setCfg(updated);
      toast('success', 'Stream filters saved');
    } catch (e) {
      toast('error', (e as Error).message);
    } finally {
      setSavingFilter(false);
    }
  }

  async function savePassword() {
    setPwError(null);
    if (newPw.length < 4) {
      setPwError('Password must be at least 4 characters');
      return;
    }
    if (newPw !== confirmPw) {
      setPwError('Passwords do not match');
      return;
    }
    setSavingPw(true);
    try {
      await api.setPassword(curPw, newPw);
      toast('success', 'Password saved — database re-encrypted');
      setAuthEnabled(true);
      setCurPw('');
      setNewPw('');
      setConfirmPw('');
      // The session secret rotated; the server issued a fresh cookie, but
      // a reload guarantees a clean state everywhere.
      window.location.reload();
    } catch (e) {
      setPwError((e as Error).message);
      setSavingPw(false);
    }
  }

  async function scan() {
    setScanning(true);
    try {
      const r = await api.scanLibrary();
      toast('success', `Scan complete — ${r.indexed} files indexed`);
    } catch (e) {
      toast('error', (e as Error).message);
    } finally {
      setScanning(false);
    }
  }

  if (!cfg) {
    return (
      <div className="flex gap-2 p-8">
        <span className="loading-dot" />
        <span className="loading-dot" />
        <span className="loading-dot" />
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-3xl px-5 py-8">
      <h1 className="mb-6 font-serif text-2xl font-semibold text-ink">Settings</h1>

      {/* ---- library ---- */}
      <Section icon={<FolderOpen size={15} />} title="Library folders">
        <p className="mb-2 text-[12px] text-ink-muted">
          One directory per line. Video files found inside are indexed (title,
          year, season/episode and quality are parsed from filenames).
        </p>
        <textarea
          value={libPaths}
          onChange={e => setLibPaths(e.currentTarget.value)}
          rows={4}
          placeholder="/mnt/media/movies&#10;/mnt/media/shows"
          className="w-full rounded-lg border border-hairline bg-paper-card p-3 font-mono text-[12.5px] text-ink placeholder:text-ink-muted focus:border-seal/50"
        />
        <div className="mt-2 flex gap-2">
          <button
            className="rounded-lg bg-seal px-3.5 py-1.5 text-[12.5px] font-medium text-on-seal transition-colors duration-fast hover:bg-seal-hover disabled:opacity-50"
            onClick={saveConfig}
            disabled={saving}
          >
            Save
          </button>
          <button
            className="flex items-center gap-1.5 rounded-lg border border-hairline bg-paper-card px-3.5 py-1.5 text-[12.5px] text-ink-light transition-colors duration-fast hover:text-ink disabled:opacity-50"
            onClick={scan}
            disabled={scanning}
          >
            <RefreshCw size={12} className={scanning ? 'animate-spin' : ''} />
            {scanning ? 'Scanning…' : 'Scan now'}
          </button>
        </div>
      </Section>

      {/* ---- addons ---- */}
      <Section icon={<Server size={15} />} title="Addon endpoints">
        <AddonField
          label="Torrentio"
          value={cfg.torrentio_url}
          onChange={v => setCfg({ ...cfg, torrentio_url: v })}
          hint="A Torrentio addon instance. The public one works for many titles; self-hosted instances (with debrid) are faster."
        />
        <AddonField
          label="Cinemeta"
          value={cfg.cinemeta_url}
          onChange={v => setCfg({ ...cfg, cinemeta_url: v })}
          hint="Metadata source (posters, ratings, cast, episodes). No API key needed."
        />
        <button
          className="mt-2 rounded-lg bg-seal px-3.5 py-1.5 text-[12.5px] font-medium text-on-seal transition-colors duration-fast hover:bg-seal-hover disabled:opacity-50"
          onClick={() => saveConfig2(cfg)}
          disabled={saving}
        >
          Save
        </button>
      </Section>

      {/* ---- stream filters ---- */}
      <Section icon={<Filter size={15} />} title="Stream filters">
        <p className="mb-3 text-[12px] text-ink-muted">
          Narrow Torrentio results before they reach the stream picker.
          Excluded titles never show; results are sorted by seeders.
        </p>

        <label className="mb-3 flex items-center gap-3 text-[12.5px] text-ink-light">
          Minimum seeders
          <input
            type="number"
            min={0}
            value={filter.min_seeders}
            onChange={e => setFilter({ ...filter, min_seeders: Math.max(0, Number(e.currentTarget.value) || 0) })}
            className="w-20 rounded-lg border border-hairline bg-paper-card px-2 py-1 font-mono text-[12.5px] text-ink focus:border-seal/50"
          />
          <span className="text-[11px] text-ink-muted">0 = no filtering</span>
        </label>

        <p className="mb-1.5 text-[11.5px] font-medium text-ink-light">Exclude resolutions</p>
        <div className="mb-3 flex flex-wrap gap-1.5">
          {['2160p', '1440p', '1080p', '720p', '480p'].map(res => (
            <ChipToggle
              key={res}
              label={res}
              active={filter.exclude_resolutions.includes(res)}
              onClick={() =>
                setFilter({
                  ...filter,
                  exclude_resolutions: filter.exclude_resolutions.includes(res)
                    ? filter.exclude_resolutions.filter(x => x !== res)
                    : [...filter.exclude_resolutions, res],
                })
              }
            />
          ))}
        </div>

        <p className="mb-1.5 text-[11.5px] font-medium text-ink-light">Exclude tags (cam, x265, upscaled…)</p>
        <div className="mb-2 flex flex-wrap gap-1.5">
          {['CAM', 'TS', 'HDTV', 'HEVC', 'x265', 'x264', 'UPSCALED', 'WEBRIP', 'REMUX', '3D'].map(tag => (
            <ChipToggle
              key={tag}
              label={tag}
              active={filter.exclude_tags.includes(tag)}
              onClick={() =>
                setFilter({
                  ...filter,
                  exclude_tags: filter.exclude_tags.includes(tag)
                    ? filter.exclude_tags.filter(x => x !== tag)
                    : [...filter.exclude_tags, tag],
                })
              }
            />
          ))}
          {filter.exclude_tags
            .filter(t => !COMMON_TAGS.includes(t))
            .map(tag => (
              <ChipToggle
                key={tag}
                label={tag}
                active
                onClick={() =>
                  setFilter({ ...filter, exclude_tags: filter.exclude_tags.filter(x => x !== tag) })
                }
              />
            ))}
        </div>
        <div className="mb-3 flex gap-2">
          <input
            value={customTag}
            onChange={e => setCustomTag(e.currentTarget.value)}
            onKeyDown={e => {
              if (e.key === 'Enter' && customTag.trim()) {
                setFilter({ ...filter, exclude_tags: [...new Set([...filter.exclude_tags, customTag.trim().toUpperCase()])] });
                setCustomTag('');
              }
            }}
            placeholder="Add a tag…"
            className="w-40 rounded-lg border border-hairline bg-paper-card px-2.5 py-1.5 text-[12px] text-ink placeholder:text-ink-muted focus:border-seal/50"
          />
          <button
            className="rounded-lg border border-hairline px-2.5 py-1.5 text-[12px] text-ink-muted transition-colors duration-fast hover:text-ink"
            onClick={() => {
              if (customTag.trim()) {
                setFilter({ ...filter, exclude_tags: [...new Set([...filter.exclude_tags, customTag.trim().toUpperCase()])] });
                setCustomTag('');
              }
            }}
          >
            Add
          </button>
        </div>

        <button
          className="rounded-lg bg-seal px-3.5 py-1.5 text-[12.5px] font-medium text-on-seal transition-colors duration-fast hover:bg-seal-hover disabled:opacity-50"
          onClick={saveFilter}
          disabled={savingFilter}
        >
          {savingFilter ? 'Saving…' : 'Save filters'}
        </button>
      </Section>

      {/* ---- security ---- */}
      <Section icon={<Lock size={15} />} title="Password & encryption">
        <p className="mb-3 text-[12px] text-ink-muted">
          {authEnabled
            ? 'Password protection is on. The same password encrypts the database at rest (AES-256-GCM, Argon2id key); the server seals it on shutdown and asks for the password on startup.'
            : 'Set a password to protect the app on untrusted networks. The password also encrypts the database at rest (AES-256-GCM, Argon2id key).'}
        </p>
        {authEnabled && (
          <input
            type="password"
            value={curPw}
            onChange={e => setCurPw(e.currentTarget.value)}
            placeholder="Current password"
            aria-label="Current password"
            className="mb-2 w-full max-w-xs rounded-lg border border-hairline bg-paper px-3 py-1.5 text-[12.5px] text-ink placeholder:text-ink-muted focus:border-seal/50"
          />
        )}
        <input
          type="password"
          value={newPw}
          onChange={e => setNewPw(e.currentTarget.value)}
          placeholder={authEnabled ? 'New password' : 'Password'}
          aria-label="New password"
          className="mb-2 w-full max-w-xs rounded-lg border border-hairline bg-paper px-3 py-1.5 text-[12.5px] text-ink placeholder:text-ink-muted focus:border-seal/50"
        />
        <input
          type="password"
          value={confirmPw}
          onChange={e => setConfirmPw(e.currentTarget.value)}
          placeholder="Confirm password"
          aria-label="Confirm password"
          className="mb-2 w-full max-w-xs rounded-lg border border-hairline bg-paper px-3 py-1.5 text-[12.5px] text-ink placeholder:text-ink-muted focus:border-seal/50"
        />
        {pwError && <p className="mb-2 text-[12px] text-cinnabar">{pwError}</p>}
        <div className="flex gap-2">
          <button
            className="rounded-lg bg-seal px-3.5 py-1.5 text-[12.5px] font-medium text-on-seal transition-colors duration-fast hover:bg-seal-hover disabled:opacity-50"
            onClick={savePassword}
            disabled={savingPw || !newPw}
          >
            {savingPw ? 'Saving…' : authEnabled ? 'Change password' : 'Set password'}
          </button>
          {authEnabled && (
            <button
              className="flex items-center gap-1.5 rounded-lg border border-hairline px-3.5 py-1.5 text-[12.5px] text-ink-muted transition-colors duration-fast hover:text-ink"
              onClick={async () => {
                try {
                  await api.logout();
                  window.location.reload();
                } catch (e) {
                  toast('error', (e as Error).message);
                }
              }}
            >
              <LogOut size={12} /> Log out
            </button>
          )}
        </div>
      </Section>

      {/* ---- appearance ---- */}
      <Section icon={<Palette size={15} />} title="Appearance">
        <div className="mb-3 flex items-center gap-2">
          <button
            className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-[12.5px] transition-colors duration-fast ${
              theme.mode === 'light'
                ? 'bg-seal text-on-seal'
                : 'border border-hairline bg-paper-card text-ink-muted hover:text-ink'
            }`}
            onClick={() => setMode('light')}
          >
            <Sun size={13} /> Light
          </button>
          <button
            className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-[12.5px] transition-colors duration-fast ${
              theme.mode === 'dark'
                ? 'bg-seal text-on-seal'
                : 'border border-hairline bg-paper-card text-ink-muted hover:text-ink'
            }`}
            onClick={() => setMode('dark')}
          >
            <Moon size={13} /> Dark
          </button>
          <button
            className="ml-auto flex items-center gap-1.5 rounded-lg border border-hairline px-3 py-1.5 text-[12px] text-ink-muted transition-colors duration-fast hover:text-cinnabar"
            onClick={resetTheme}
          >
            <RotateCcw size={12} /> Reset
          </button>
        </div>
        <p className="mb-2 text-[12px] text-ink-muted">
          Custom accents — each color overrides one palette variable and is
          saved on the server, so every browser on this server gets it.
        </p>
        <div className="grid grid-cols-2 gap-3">
          <ColorField name="Accent (seal)" varName="--seal" value={theme.vars['--seal']} />
          <ColorField name="Accent hover" varName="--seal-hover" value={theme.vars['--seal-hover']} />
          <ColorField name="Danger (cinnabar)" varName="--cinnabar" value={theme.vars['--cinnabar']} />
          <ColorField name="Success (moss)" varName="--moss" value={theme.vars['--moss']} />
        </div>
      </Section>

      {/* ---- status ---- */}
      <Section icon={<Check size={15} />} title="Server">
        <ul className="flex flex-col gap-1 font-mono text-[12px] text-ink-muted">
          <li>
            version: <span className="text-ink-light">{status?.version ?? '?'}</span>
          </li>
          <li>
            ffmpeg:{' '}
            <span className={status?.ffmpeg ? 'text-moss' : 'text-cinnabar'}>
              {status ? (status.ffmpeg ? 'available (remux + subtitles enabled)' : 'missing — audio-track selection and subtitle extraction disabled') : 'checking…'}
            </span>
          </li>
          <li>
            data dir: <span className="text-ink-light">{cfg.data_dir}</span>
          </li>
        </ul>
      </Section>
    </div>
  );

  function saveConfig2(c: Config) {
    saveAddons(c.torrentio_url, c.cinemeta_url);
  }
}

function Section({
  icon,
  title,
  children,
}: {
  icon: ComponentChildren;
  title: string;
  children: ComponentChildren;
}) {
  return (
    <section className="mb-6 rounded-lg border border-hairline bg-paper-card/70 p-4">
      <h2 className="mb-3 flex items-center gap-2 text-[13px] font-semibold uppercase tracking-[0.12em] text-ink-muted">
        <span className="text-seal">{icon}</span> {title}
      </h2>
      {children}
    </section>
  );
}

function AddonField({
  label,
  value,
  onChange,
  hint,
}: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  hint: string;
}) {
  return (
    <label className="mb-3 block">
      <span className="mb-1 block text-[12px] font-medium text-ink-light">{label}</span>
      <input
        value={value}
        onChange={e => onChange(e.currentTarget.value)}
        className="w-full rounded-lg border border-hairline bg-paper-card px-3 py-2 font-mono text-[12.5px] text-ink focus:border-seal/50"
      />
      <span className="mt-1 block text-[11px] text-ink-muted">{hint}</span>
    </label>
  );
}

// ColorField: hex color input that stores the palette variable as an
// "R G B" channel triple (the format the Tailwind config consumes).
function ColorField({
  name,
  varName,
  value,
}: {
  name: string;
  varName: string;
  value?: string;
}) {
  const hex = value ? tripleToHex(value) : '';
  return (
    <label className="flex items-center gap-2 rounded-lg border border-hairline bg-paper px-3 py-2">
      <input
        type="color"
        value={hex || '#808080'}
        onChange={e => setVar(varName, hexToTriple(e.currentTarget.value))}
        className="h-7 w-9 cursor-pointer rounded border-0 bg-transparent p-0"
        aria-label={name}
      />
      <span className="flex-1">
        <span className="block text-[11.5px] font-medium text-ink-light">{name}</span>
        <span className="block font-mono text-[10px] text-ink-muted">{value ?? 'default'}</span>
      </span>
      {value && (
        <button
          className="text-ink-muted transition-colors duration-fast hover:text-cinnabar"
          onClick={() => setVar(varName, '')}
          aria-label={`Reset ${name}`}
        >
          <RotateCcw size={12} />
        </button>
      )}
    </label>
  );
}

function hexToTriple(hex: string): string {
  const n = parseInt(hex.slice(1), 16);
  return `${(n >> 16) & 255} ${(n >> 8) & 255} ${n & 255}`;
}

function tripleToHex(triple: string): string {
  const parts = triple.split(/\s+/).map(Number);
  if (parts.length !== 3 || parts.some(x => !Number.isInteger(x) || x < 0 || x > 255)) {
    return '#808080';
  }
  const [r, g, b] = parts as [number, number, number];
  return `#${[r, g, b].map(x => x.toString(16).padStart(2, '0')).join('')}`;
}
const COMMON_TAGS = ['CAM', 'TS', 'HDTV', 'HEVC', 'x265', 'x264', 'UPSCALED', 'WEBRIP', 'REMUX', '3D'];

function ChipToggle({ label, active, onClick }: { label: string; active: boolean; onClick: () => void }) {
  return (
    <button
      onClick={onClick}
      className={`chip border transition-colors duration-fast ${
        active
          ? 'border-cinnabar/50 bg-cinnabar/10 text-cinnabar'
          : 'border-hairline bg-paper-card text-ink-muted hover:text-ink'
      }`}
      aria-pressed={active}
    >
      {label}
    </button>
  );
}
