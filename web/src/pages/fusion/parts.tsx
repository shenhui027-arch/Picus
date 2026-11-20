import { Lock, Plus, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { IconButton, Input, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';

export type Pair = [string, string];

export const pairsOf = (labels: Record<string, string> | null | undefined): Pair[] => Object.entries(labels ?? {});

/** The filled pairs as a label map; blank keys are left out. */
export function labelsOf(pairs: Pair[]): Record<string, string> {
  return Object.fromEntries(pairs.map(([k, v]) => [k.trim(), v] as Pair).filter(([k]) => k !== ''));
}

/**
 * Labels as key = value rows. `lockedKeys` come from below (a `patch` map): their value can change,
 * the row cannot go.
 */
export function LabelPairs({ value, onChange, lockedKeys = [], lockNote, disabled, compact, idPrefix }: {
  value: Pair[];
  onChange: (value: Pair[]) => void;
  lockedKeys?: string[];
  lockNote?: string;
  disabled?: boolean;
  compact?: boolean;
  idPrefix?: string;
}) {
  const { t } = useTranslation('fusion');
  const set = (i: number, pair: Pair) => onChange(value.map((p, n) => (n === i ? pair : p)));
  return (
    <div className="flex flex-col gap-1.5">
      {value.map(([k, v], i) => {
        const locked = lockedKeys.includes(k);
        return (
          <div key={i} className="ui-reveal flex items-center gap-1.5">
            <div className="relative min-w-0 flex-1">
              {locked && <Lock size={10} aria-hidden className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 text-dim" />}
              <Input id={idPrefix && i === 0 ? idPrefix : undefined} value={k} readOnly={locked} disabled={disabled} aria-label={t('labels.key')} placeholder={t('labels.key')} spellCheck={false}
                onChange={e => set(i, [e.target.value, v])} className={cx('font-mono text-xs', locked && 'pl-6 text-muted', compact && 'h-7')} />
            </div>
            <span aria-hidden className="text-dim">=</span>
            <Input value={v} disabled={disabled} aria-label={t('labels.value')} placeholder={t('labels.value')} spellCheck={false}
              onChange={e => set(i, [k, e.target.value])} className={cx('min-w-0 flex-1 font-mono text-xs', compact && 'h-7')} />
            {locked ? (
              <Tooltip content={lockNote ?? t('labels.locked')}><span tabIndex={0} className="grid size-8 shrink-0 place-items-center text-dim"><Lock size={13} aria-label={t('labels.locked')} /></span></Tooltip>
            ) : (
              <IconButton label={t('labels.remove')} disabled={disabled} onClick={() => onChange(value.filter((_, n) => n !== i))}><X size={14} aria-hidden /></IconButton>
            )}
          </div>
        );
      })}
      <div>
        <button type="button" disabled={disabled} onClick={() => onChange([...value, ['', '']])}
          className="motion-fast inline-flex h-7 items-center gap-1 rounded-md px-1.5 text-xs text-muted transition-colors hover:bg-panel-2 hover:text-fg disabled:pointer-events-none disabled:opacity-60">
          <Plus size={13} aria-hidden />{t('labels.add')}
        </button>
      </div>
    </div>
  );
}

/** A score on a track with the threshold marked: filled to the score, the tick where grouping starts. */
export function ScoreMeter({ score, threshold, grouped }: { score: number; threshold: number; grouped: boolean }) {
  const { t } = useTranslation('fusion');
  const scale = Math.max(threshold * 1.6, score * 1.15, 1);
  const at = (v: number) => `${Math.min(100, Math.max(0, (v / scale) * 100))}%`;
  return (
    <div className="flex flex-col gap-1.5">
      <div className="relative h-2 rounded-full bg-panel-2">
        <div className={cx('motion-slow absolute transition-[width,background-color] inset-y-0 left-0 rounded-full', grouped ? 'bg-accent' : 'bg-dim')} style={{ width: at(score) }} />
        <div className="absolute -top-1 h-4 w-px bg-fg/70" style={{ left: at(threshold) }} aria-hidden />
      </div>
      <div className="relative h-4 text-[11px] tabular-nums text-dim">
        <span className={cx('absolute left-0', grouped ? 'text-accent-fg' : 'text-muted')}>{t('try.score', { score })}</span>
        <span className="absolute -translate-x-1/2 whitespace-nowrap" style={{ left: at(threshold) }}>{t('try.threshold', { threshold })}</span>
      </div>
    </div>
  );
}
