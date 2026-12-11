// App shell: header nav + route switching. The player route renders
// fullscreen without the shell chrome.

import { useEffect, useState } from 'preact/compat';
import { Home as HomeIcon, Search, Settings as SettingsIcon } from 'lucide-preact';
import { navigate, useRoute } from './router';
import { api } from './api';
import { Home } from './pages/Home';
import { SearchPage } from './pages/Search';
import { Detail } from './pages/Detail';
import { Player } from './pages/Player';
import { SettingsPage } from './pages/Settings';
import { Login } from './pages/Login';
import { ToastHost } from './components/Toast';

export function App() {
  const route = useRoute();

  // ---- password gate ----
  // 'checking' while the auth status resolves, 'locked' shows the login
  // screen, 'open' renders the app. Any 401 from the API flips it to
  // 'locked' (session expired, or password mode and not signed in).
  const [authState, setAuthState] = useState<'checking' | 'open' | 'locked'>('checking');
  useEffect(() => {
    let live = true;
    api
      .authStatus()
      .then(st => {
        if (!live) return;
        setAuthState(st.enabled && !st.authenticated ? 'locked' : 'open');
      })
      .catch(() => {
        if (live) setAuthState('open');
      });
    const onUnauth = () => setAuthState('locked');
    window.addEventListener('delta:unauthorized', onUnauth);
    return () => {
      live = false;
      window.removeEventListener('delta:unauthorized', onUnauth);
    };
  }, []);

  // Keyboard shortcut: "/" focuses search from anywhere but the player.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === '/' && !route.path.startsWith('/watch')) {
        const el = document.activeElement;
        if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) return;
        e.preventDefault();
        navigate('/search?q=');
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [route.path]);

  if (authState === 'checking') {
    return (
      <div className="flex h-full items-center justify-center gap-2">
        <span className="loading-dot" />
        <span className="loading-dot" />
        <span className="loading-dot" />
      </div>
    );
  }
  if (authState === 'locked') {
    return (
      <>
        <Login onUnlocked={() => window.location.reload()} />
        <ToastHost />
      </>
    );
  }

  if (route.path.startsWith('/watch')) {
    return (
      <>
        <Player />
        <ToastHost />
      </>
    );
  }

  return (
    <div className="flex h-full flex-col">
      <header className="sticky top-0 z-40 flex items-center gap-4 border-b border-hairline bg-paper/85 px-5 py-2.5 backdrop-blur">
        <button
          className="flex items-center gap-2 text-ink transition-opacity duration-fast hover:opacity-80"
          onClick={() => navigate('/')}
          aria-label="Delta home"
        >
          {/* Delta sign: the triangle. Same shape as the favicon. */}
          <svg width="19" height="19" viewBox="0 0 24 24" className="text-seal" fill="currentColor" aria-hidden>
            <path d="M12 3.2 L22 20.8 H2 Z" />
          </svg>
          <span className="font-serif text-lg font-semibold tracking-wide">Delta</span>
        </button>

        <nav className="flex items-center gap-1 text-[13px]">
          <NavButton active={route.path === '/'} onClick={() => navigate('/')} icon={<HomeIcon size={14} />} label="Home" />
          <NavButton active={route.path.startsWith('/search')} onClick={() => navigate('/search?q=')} icon={<Search size={14} />} label="Search" />
          <NavButton active={route.path === '/settings'} onClick={() => navigate('/settings')} icon={<SettingsIcon size={14} />} label="Settings" />
        </nav>

        <span className="ml-auto font-mono text-[10px] uppercase tracking-[0.14em] text-ink-muted">
          movies · shows
        </span>
      </header>

      <main className="flex-1 overflow-y-auto">
        {route.path === '/' && <Home />}
        {route.path.startsWith('/search') && <SearchPage />}
        {route.path.startsWith('/title/') && <Detail />}
        {route.path === '/settings' && <SettingsPage />}
        {!route.path.startsWith('/') && <Home />}
      </main>

      <ToastHost />
    </div>
  );
}

function NavButton({
  active,
  onClick,
  icon,
  label,
}: {
  active: boolean;
  onClick: () => void;
  icon: preact.JSX.Element;
  label: string;
}) {
  return (
    <button
      onClick={onClick}
      className={`flex items-center gap-1.5 rounded-md px-2.5 py-1.5 transition-colors duration-fast ${
        active
          ? 'bg-seal-light text-seal font-medium'
          : 'text-ink-muted hover:bg-seal/8 hover:text-ink'
      }`}
    >
      {icon}
      {label}
    </button>
  );
}