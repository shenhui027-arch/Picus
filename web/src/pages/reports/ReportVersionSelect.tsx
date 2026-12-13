import { ArrowRight, Check, ChevronDown } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Input, Popover, PopoverContent, PopoverTrigger, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import { positiveId } from './format';

/** Keep long histories bounded while allowing an exact revision on either side of a comparison. */
export function ReportVersionSelect({ latest, value, label, onChange, className }: {
  latest: number;
  value: number;
  label: string;
  onChange: (version: number) => void;
  className: string;
}) {
  const { t } = useTranslation('reports');
  const [open, setOpen] = useState(false);
  const [input, setInput] = useState('');
  const title = (v: number) => v === latest ? t('detail.versionLatest', { version: v }) : `v${v}`;
  const versions = Array.from({ length: Math.min(20, latest) }, (_, i) => latest - i);
  const name = `${label} v${value}`;
  const caption = value === latest ? (
    <>
      <span className="hidden @max-[340px]/toolbar:inline">v{value}</span>
      <span className="@max-[340px]/toolbar:hidden">{title(value)}</span>
    </>
  ) : title(value);
  if (latest <= 20) {
    return (
      <Select value={String(value)} onValueChange={v => onChange(Number(v))}>
        <SelectTrigger className={className} aria-label={name}>
          <SelectValue>{caption}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          {versions.map(v => <SelectItem key={v} value={String(v)}>{title(v)}</SelectItem>)}
        </SelectContent>
      </Select>
    );
  }

  const target = positiveId(input.trim());
  const valid = target !== null && target <= latest;
  const jump = (v: number) => {
    setOpen(false);
    if (v !== value) onChange(v);
  };
  return (
    <Popover open={open} onOpenChange={next => { setOpen(next); setInput(''); }}>
      <PopoverTrigger asChild>
        <Button className={className} aria-label={name}>
          {caption}<ChevronDown size={13} aria-hidden />
        </Button>
      </PopoverTrigger>
      <PopoverContent className="w-56 p-2" aria-label={label}>
        <form className="flex items-center gap-1.5" onSubmit={event => {
          event.preventDefault();
          if (valid) jump(target);
        }}>
          <Input
            value={input}
            onChange={event => setInput(event.target.value)}
            inputMode="numeric"
            aria-label={t('detail.versionNumber', { latest })}
            aria-invalid={!!input && !valid}
            placeholder={t('detail.versionNumber', { latest })}
            className="min-w-0 flex-1"
          />
          <Button type="submit" disabled={!valid} aria-label={t('detail.goToVersion')}><ArrowRight size={14} aria-hidden /></Button>
        </form>
        {input && !valid && <p role="status" className="mt-1.5 px-1 text-xs text-bad-text">{t('detail.versionNumber', { latest })}</p>}
        <div className="mt-2 max-h-56 overflow-y-auto overscroll-contain border-t border-line pt-1">
          {[...new Set([...versions, value, 1])].map(v => (
            <button
              key={v}
              type="button"
              className="motion-fast flex w-full items-center justify-between rounded px-2 py-1.5 text-[13px] tabular-nums transition-colors hover:bg-panel-2 aria-current:bg-selected"
              aria-current={v === value ? 'true' : undefined}
              onClick={() => jump(v)}
            >
              {title(v)}{v === value && <Check size={14} aria-hidden />}
            </button>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  );
}
