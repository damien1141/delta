// Toast stack: fire via window.dispatchEvent(new CustomEvent('delta:toast',
// {detail: {level, message}})) from anywhere; <ToastHost /> renders them.

import { useEffect, useState } from 'preact/compat';
import { AlertTriangle, CheckCircle2, Info, X } from 'lucide-preact';

export interface ToastMsg {
  id: number;
  level: 'info' | 'success' | 'error';
  message: string;
}

let nextId = 1;

export function toast(level: ToastMsg['level'], message: string) {
  window.dispatchEvent(
    new CustomEvent('delta:toast', { detail: { level, message } }),
  );
}

export function ToastHost() {
  const [toasts, setToasts] = useState<ToastMsg[]>([]);

  useEffect(() => {
    const onToast = (e: Event) => {
      const d = (e as CustomEvent).detail as { level: ToastMsg['level']; message: string };
      const t: ToastMsg = { id: nextId++, level: d.level, message: d.message };
      setToasts(prev => [...prev, t]);
      setTimeout(() => {
        setToasts(prev => prev.filter(x => x.id !== t.id));
      }, d.level === 'error' ? 8000 : 4000);
    };
    window.addEventListener('delta:toast', onToast);
    return () => window.removeEventListener('delta:toast', onToast);
  }, []);

  if (toasts.length === 0) return null;

  return (
    <div className="fixed bottom-4 right-4 z-[100] flex flex-col gap-2">
      {toasts.map(t => (
        <div key={t.id} className={`toast toast-${t.level}`} role="status">
          <span className="mt-0.5 shrink-0">
            {t.level === 'error' && <AlertTriangle size={15} className="text-cinnabar" />}
            {t.level === 'success' && <CheckCircle2 size={15} className="text-moss" />}
            {t.level === 'info' && <Info size={15} className="text-seal" />}
          </span>
          <span className="flex-1 text-[13px] leading-snug text-ink-light">{t.message}</span>
          <button
            className="shrink-0 text-ink-muted hover:text-ink transition-colors duration-fast"
            onClick={() => setToasts(prev => prev.filter(x => x.id !== t.id))}
            aria-label="Dismiss"
          >
            <X size={13} />
          </button>
        </div>
      ))}
    </div>
  );
}