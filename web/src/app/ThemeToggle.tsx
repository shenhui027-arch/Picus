import { Moon, Sun } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { DropdownMenuItem } from '../ui/DropdownMenu';
import { Tooltip } from '../ui/Tooltip';
import { useColorMode } from '../ui/useColorMode';

export function ThemeToggle({ compact = false }: { compact?: boolean }) {
  const { t } = useTranslation('common');
  const light = useColorMode() === 'light';
  const Icon = light ? Moon : Sun;
  const action = t(light ? 'userMenu.toDark' : 'userMenu.toLight');
  const toggle = () => {
    const theme = light ? 'dark' : 'light';
    document.documentElement.dataset.theme = theme;
    try {
      localStorage.setItem('picus.theme', theme);
    } catch (error) {
      console.warn('Unable to persist theme preference', error);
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
