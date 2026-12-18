import { Moon, Sun } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { DropdownMenuItem, Tooltip } from '../ui';

let themeSwitchTimer: number | undefined;

export function ThemeToggle({ compact = false }: { compact?: boolean }) {
  const { t } = useTranslation('common');
  const [light, setLight] = useState(() => typeof document !== 'undefined' && document.documentElement.dataset.theme === 'light');
  const Icon = light ? Moon : Sun;
  const action = t(light ? 'userMenu.toDark' : 'userMenu.toLight');
  const toggle = () => {
    const theme = light ? 'dark' : 'light';
    const root = document.documentElement;
    const reduceMotion = typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    if (!reduceMotion) {
      root.classList.add('theme-switching');
      if (themeSwitchTimer !== undefined) window.clearTimeout(themeSwitchTimer);
      themeSwitchTimer = window.setTimeout(() => {
        root.classList.remove('theme-switching');
        themeSwitchTimer = undefined;
      }, 220);
    }
    root.dataset.theme = theme;
    setLight(!light);
    try {
      localStorage.setItem('picus.theme', theme);
    } catch {
      // Theme changes still work in the current document when storage is blocked.
    }
  };

  if (compact) return (
    <Tooltip content={action}>
      <button type="button" aria-label={action} onClick={toggle}
        className="motion-fast grid size-9 place-items-center rounded-lg text-muted transition-colors hover:bg-panel-2 hover:text-fg pointer-coarse:size-11">
        <Icon size={17} aria-hidden />
      </button>
    </Tooltip>
  );

  return (
    <DropdownMenuItem onSelect={toggle}>
      <Icon size={15} aria-hidden />{action}
    </DropdownMenuItem>
  );
}
