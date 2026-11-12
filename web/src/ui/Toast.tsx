import * as Primitive from '@radix-ui/react-toast';
import { AlertTriangle, CheckCircle2, Info, X, XCircle } from 'lucide-react';
import { useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import type { Tone } from './Badge';

type ToastTone = Exclude<Tone, 'accent'>;
type Item = { id: number; title: string; description?: string; tone: ToastTone; open: boolean };

// A tiny module-level store so `toast()` can be called from anywhere (event handlers, mutation callbacks).
let items: Item[] = [];
let nextId = 1;
const listeners = new Set<() => void>();

function publish(next: Item[]) {
  items = next;
  listeners.forEach(listener => listener());
}

/** Shows a notification. Success and failure of an action the user just took; not for errors that belong next to a field. */
export function toast({ title, description, tone = 'neutral' }: { title: string; description?: string; tone?: ToastTone }) {
  publish([...items, { id: nextId++, title, description, tone, open: true }]);
}

// The item stays mounted for the exit animation, then is dropped.
function dismiss(id: number) {
  publish(items.map(item => (item.id === id ? { ...item, open: false } : item)));
  // Long enough for the exit animation, whose length is the motion token (zero when motion is reduced).
  const exit = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--motion-base')) || 0;
  setTimeout(() => publish(items.filter(item => item.id !== id)), exit + 50);
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
};

const icons: Record<ToastTone, { Icon: typeof Info; className: string }> = {
  ok: { Icon: CheckCircle2, className: 'text-ok' },
  warn: { Icon: AlertTriangle, className: 'text-warn' },
  bad: { Icon: XCircle, className: 'text-bad' },
  info: { Icon: Info, className: 'text-info' },
  neutral: { Icon: Info, className: 'text-muted' },
};

/** Mount once at the app root. */
export function Toaster() {
  const { t } = useTranslation('ui');
  const current = useSyncExternalStore(subscribe, () => items);
  return (
    <Primitive.Provider swipeDirection="right" duration={5000}>
      {current.map(item => {
        const { Icon, className } = icons[item.tone];
        return (
          <Primitive.Root
            key={item.id}
            open={item.open}
            onOpenChange={open => { if (!open) dismiss(item.id); }}
            className="ui-toast flex items-start gap-2.5 rounded-lg border border-line-strong bg-panel p-3 shadow-xl shadow-black/50"
          >
            <Icon size={16} aria-hidden className={`mt-0.5 shrink-0 ${className}`} />
            <div className="min-w-0 flex-1">
              <Primitive.Title className="text-[13px] font-semibold leading-5">{item.title}</Primitive.Title>
              {item.description && <Primitive.Description className="mt-0.5 break-words text-xs leading-4 text-muted">{item.description}</Primitive.Description>}
            </div>
            <Primitive.Close aria-label={t('toast.close')} className="-mr-1 -mt-0.5 grid size-6 shrink-0 place-items-center rounded-md text-muted hover:bg-panel-2 hover:text-fg">
              <X size={14} aria-hidden />
            </Primitive.Close>
          </Primitive.Root>
        );
      })}
      <Primitive.Viewport label={t('toast.label')} className="fixed bottom-0 right-0 z-[60] m-0 flex w-[380px] max-w-[100vw] list-none flex-col gap-2 p-4 outline-none" />
    </Primitive.Provider>
  );
}
