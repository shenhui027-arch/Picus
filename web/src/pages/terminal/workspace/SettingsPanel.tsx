import { Check, Minus, Plus } from 'lucide-react';
import { useId, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../../lib/format';
import { Button, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch, ToggleChips, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { BarButton } from './bits';
import { defaults, fontSizes, scrollbackOptions, type TerminalSettings } from './settings';
import { fontStacks, schemes } from './themes';

function Row({ label, children, htmlFor }: { label: string; children: ReactNode; htmlFor?: string }) {
  return (
    <div className="flex min-h-8 items-center justify-between gap-3">
      <label htmlFor={htmlFor} className="whitespace-nowrap text-[13px] text-muted">{label}</label>
      {children}
    </div>
  );
}

function Toggle({ label, checked, onChange }: { label: string; checked: boolean; onChange: (value: boolean) => void }) {
  const id = useId();
  return <Row label={label} htmlFor={id}><Switch id={id} checked={checked} onCheckedChange={onChange} /></Row>;
}

/** Appearance and behaviour of the terminals, applied to every pane as it changes. */
export function SettingsPanel({ settings, update, reset }: { settings: TerminalSettings; update: (change: Partial<TerminalSettings>) => void; reset: () => void }) {
  const { t } = useTranslation('terminalWorkspace');
  const { t: tTerm } = useTranslation('terminal', { keyPrefix: 'workspace' });
  const fontId = useId();
  const scrollId = useId();
  const size = (delta: number) => update({ fontSize: Math.min(fontSizes.max, Math.max(fontSizes.min, settings.fontSize + delta)) });

  return (
    <div className="flex flex-col gap-1">
      <p className="pb-1 text-[13px] font-semibold">{t('settings.title')}</p>

      <Row label={t('settings.fontSize')}>
        <span className="flex items-center gap-0.5 rounded-lg border border-line-strong bg-bg p-0.5">
          <BarButton label={t('cmd.fontDown')} shortcut="," className="size-6" disabled={settings.fontSize <= fontSizes.min} onClick={() => size(-1)}><Minus size={13} aria-hidden /></BarButton>
          <span aria-live="polite" className="w-7 text-center text-xs tabular-nums">{formatNumber(settings.fontSize)}</span>
          <BarButton label={t('cmd.fontUp')} shortcut="." className="size-6" disabled={settings.fontSize >= fontSizes.max} onClick={() => size(1)}><Plus size={13} aria-hidden /></BarButton>
        </span>
      </Row>

      <Row label={t('settings.font')} htmlFor={fontId}>
        <Select value={settings.font} onValueChange={value => update({ font: value as TerminalSettings['font'] })}>
          <SelectTrigger id={fontId} className="w-44"><SelectValue /></SelectTrigger>
          <SelectContent>
            {fontStacks.map(font => <SelectItem key={font.id} value={font.id}>{t(`fonts.${font.id}`)}</SelectItem>)}
          </SelectContent>
        </Select>
      </Row>

      <div className="flex flex-col gap-1.5 py-1">
        <span id={`${fontId}-scheme`} className="text-[13px] text-muted">{t('settings.scheme')}</span>
        <div role="radiogroup" aria-labelledby={`${fontId}-scheme`} className="grid grid-cols-4 gap-1.5">
          {schemes.map(scheme => {
            const on = settings.scheme === scheme.id;
            const colors = [scheme.theme.red, scheme.theme.green, scheme.theme.yellow, scheme.theme.blue, scheme.theme.magenta];
            return (
              <Tooltip key={scheme.id} content={t(`schemes.${scheme.id}`)}>
                <button
                  type="button"
                  role="radio"
                  aria-checked={on}
                  aria-label={t(`schemes.${scheme.id}`)}
                  onClick={() => update({ scheme: scheme.id })}
                  className={cx('motion-fast relative flex h-11 flex-col justify-between rounded-md border p-1.5 text-left transition-[border-color,transform] active:scale-[0.97]', on ? 'border-accent-fg' : 'border-line-strong hover:border-dim')}
                  style={{ background: scheme.theme.background, color: scheme.theme.foreground }}
                >
                  <span className="min-w-0 truncate text-[10px] font-medium leading-3">{t(`schemes.${scheme.id}`)}</span>
                  <span aria-hidden className="flex gap-0.5">
                    {colors.map((color, index) => <span key={index} className="size-1.5 rounded-full" style={{ background: color }} />)}
                  </span>
                  {on && <Check size={11} aria-hidden className="absolute bottom-1 right-1" />}
                </button>
              </Tooltip>
            );
          })}
        </div>
      </div>

      <Row label={t('settings.cursor')}>
        <ToggleChips
          single
          aria-label={t('settings.cursor')}
          value={[settings.cursorStyle]}
          onChange={([value]) => update({ cursorStyle: value })}
          options={(['block', 'bar', 'underline'] as const).map(value => ({ value, label: t(`cursor.${value}`) }))}
          className="gap-1"
        />
      </Row>
      <Toggle label={t('settings.cursorBlink')} checked={settings.cursorBlink} onChange={cursorBlink => update({ cursorBlink })} />
      <div className="my-1 h-px bg-line" />
      <Toggle label={t('settings.copyOnSelect')} checked={settings.copyOnSelect} onChange={copyOnSelect => update({ copyOnSelect })} />
      <Toggle label={tTerm('settings.rightClickDirect')} checked={settings.rightClickDirect} onChange={rightClickDirect => update({ rightClickDirect })} />
      <Toggle label={t('settings.confirmMultiline')} checked={settings.confirmMultiline} onChange={confirmMultiline => update({ confirmMultiline })} />
      <Row label={t('settings.scrollback')} htmlFor={scrollId}>
        <Select value={String(settings.scrollback)} onValueChange={value => update({ scrollback: Number(value) })}>
          <SelectTrigger id={scrollId} className="w-32"><SelectValue /></SelectTrigger>
          <SelectContent>
            {scrollbackOptions.map(option => <SelectItem key={option} value={String(option)}>{t('settings.lines', { count: option, value: formatNumber(option) })}</SelectItem>)}
          </SelectContent>
        </Select>
      </Row>
      <div className="flex justify-end pt-1">
        <Button size="sm" variant="ghost" disabled={JSON.stringify({ ...settings, filesWidth: 0 }) === JSON.stringify({ ...defaults, filesWidth: 0 })} onClick={reset}>{t('settings.reset')}</Button>
      </div>
    </div>
  );
}
