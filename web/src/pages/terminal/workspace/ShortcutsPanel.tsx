import { useTranslation } from 'react-i18next';
import { Kbd } from './bits';
import { bindings, isMac, keyLabel } from './shortcuts';

/** Every workspace shortcut, plus the copy and paste keys the terminal itself understands. */
export function ShortcutsPanel() {
  const { t } = useTranslation('terminalWorkspace');
  const mod = isMac ? '⌘' : 'Ctrl+';
  const rows: [string, string][] = [
    ...bindings.map(binding => [t(`cmd.${binding.command}`), keyLabel(binding.label)] as [string, string]),
    [t('cmd.goToTab'), keyLabel('1…9')],
    [t('cmd.copy'), isMac ? '⌘C' : `${mod}Shift+C`],
    [t('cmd.paste'), isMac ? '⌘V' : `${mod}Shift+V`],
  ];
  return (
    <div className="flex flex-col gap-1">
      <p className="pb-1 text-[13px] font-semibold">{t('shortcuts.title')}</p>
      <dl className="m-0 grid grid-cols-[minmax(0,1fr)_max-content] items-center gap-x-4 gap-y-1.5 text-[13px]">
        {rows.map(([label, key]) => (
          <div key={label} className="contents">
            <dt className="truncate text-muted">{label}</dt>
            <dd className="m-0 text-right"><Kbd>{key}</Kbd></dd>
          </div>
        ))}
      </dl>
    </div>
  );
}
