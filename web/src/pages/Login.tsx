// Login screen: shown when password protection is enabled and no valid
// session exists. The password also decrypts the database server-side, so a
// successful login is what unlocks the whole app.

import { useState } from 'preact/compat';
import { api } from '../api';

export function Login({ onUnlocked }: { onUnlocked: () => void }) {
  const [password, setPassword] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  async function submit(e?: Event) {
    e?.preventDefault();
    if (!password || busy) return;
    setBusy(true);
    setError(null);
    try {
      await api.login(password);
      // Full reload: every page's data was fetched (and failed) while
      // locked; a clean reload re-fetches it all with the new session.
      window.location.reload();
    } catch (err) {
      setError((err as Error).message);
      setBusy(false);
    }
  }

  return (
    <div className="flex h-full items-center justify-center px-5">
      <form
        onSubmit={submit}
        className="w-full max-w-sm rounded-xl border border-hairline bg-paper-card p-8 shadow-sm"
      >
        <div className="mb-6 flex flex-col items-center gap-2">
          <svg width="34" height="34" viewBox="0 0 24 24" className="text-seal" fill="currentColor" aria-hidden>
            <path d="M12 3.2 L22 20.8 H2 Z" />
          </svg>
          <h1 className="font-serif text-xl font-semibold text-ink">Delta</h1>
          <p className="text-[12px] text-ink-muted">This server is password protected</p>
        </div>
        <input
          type="password"
          autoFocus
          value={password}
          onChange={e => setPassword(e.currentTarget.value)}
          placeholder="Password"
          aria-label="Password"
          className="w-full rounded-lg border border-hairline bg-paper px-3 py-2 text-[13px] text-ink placeholder:text-ink-muted focus:border-seal/50"
        />
        {error && <p className="mt-2 text-[12px] text-cinnabar">{error}</p>}
        <button
          type="submit"
          disabled={busy || !password}
          className="mt-4 w-full rounded-lg bg-seal px-3 py-2 text-[13px] font-medium text-on-seal transition-colors duration-fast hover:bg-seal-hover disabled:opacity-50"
        >
          {busy ? 'Unlocking…' : 'Unlock'}
        </button>
      </form>
    </div>
  );
}