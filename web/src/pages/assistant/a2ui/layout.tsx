import { Check, CircleAlert, CircleCheck, CircleX, Info, TriangleAlert, X } from 'lucide-react';
import { Children, type CSSProperties, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { CopyButton } from '../../../ui/CopyButton';
import { highlight, type TokenKind } from './highlight';
import { IconView } from './icons';
import type { LayoutMode } from './surface';
import { figureTarget, useFigureRows } from './figureTarget';
import { useFigureSelection } from './useFigureSelection';
import { TextMarkdown } from './markdown';
import './layout.css';

/**
 * Layout of an interface: grids, titled sections, callouts, a headline, code and steps. The model picks
 * them and fills in the words; spacing, type and color are decided here, so every answer is laid out
 * the same way.
 */

export type LayoutTone = 'info' | 'good' | 'warn' | 'bad' | 'neutral';

const toneStyle: Record<LayoutTone, { ink: string; soft: string; edge: string; Icon: typeof Info }> = {
  info: { ink: 'text-info', soft: 'bg-info-soft', edge: 'var(--color-info)', Icon: Info },
  good: { ink: 'text-ok', soft: 'bg-ok-soft', edge: 'var(--color-ok)', Icon: CircleCheck },
  warn: { ink: 'text-warn', soft: 'bg-warn-soft', edge: 'var(--color-warn)', Icon: TriangleAlert },
  bad: { ink: 'text-bad', soft: 'bg-bad-soft', edge: 'var(--color-bad)', Icon: CircleX },
  neutral: { ink: 'text-muted', soft: 'bg-panel-2/60', edge: 'var(--color-line-strong)', Icon: CircleAlert },
};

/**
 * Columns that fill the width: as many as `columns` while each stays at least `min` wide, fewer on a
 * narrow screen, one on a phone.
 */
function cellBasis(n: number, mode?: LayoutMode) {
  // Reserve a 2:1 plot at the 180px skeleton height, padding and borders. Dense plots also need an axis gutter.
  const least = mode === 'smallPlot' ? 'calc(2 * 180px + 1.5rem + 2px)'
    : mode === 'plot' ? 'calc(2 * 180px + 6rem + 1.5rem + 2px)' : mode === 'compact' ? '9.25rem' : n >= 3 ? '8.5rem' : '13rem';
  // A wrapped last row shares the remaining width. The parent can be a 360px dock
  // on a large monitor, so base the fit on the row itself, never on the viewport.
  return mode === 'stack' ? '100%' : `min(100%, max(${least}, calc((100% - ${n - 1} * 0.75rem) / ${n})))`;
}

export function GridView({ columns = 2, kids, mode, cells }: {
  columns?: number; kids: ReactNode[]; mode?: LayoutMode; cells?: (LayoutMode | undefined)[];
}) {
  const n = Math.min(Math.max(Math.round(columns), 1), 4);
  return (
    <div data-compact={mode === 'compact' ? n : undefined} className="picus-a2ui-grid flex min-w-0 flex-wrap gap-3" style={{ '--picus-cell': cellBasis(n, mode) } as CSSProperties}>
      {Children.map(kids, (child, index) => {
        const cell = cells?.[index];
        const compact = cell === 'compact' || cell === 'smallPlot' || cell === 'plot';
        return <div className="flex flex-col" style={compact ? { flexBasis: cellBasis(n, cell) } : undefined}>{child}</div>;
      })}
    </div>
  );
}

/** A titled part of an interface. */
export function SectionView({ componentId = '', title, subtitle, icon, kids }: { componentId?: string; title: string; subtitle?: string; icon?: string; kids: ReactNode[] }) {
  const choice = useFigureSelection(componentId, title);
  return (
    <section className="flex flex-col gap-3 pt-1">
      <header {...figureTarget(choice)} className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        {icon && (
          <span className="flex w-5 shrink-0 justify-center text-accent-fg">
            <IconView name={icon} size={16} inherit />
          </span>
        )}
        <h3 className="m-0 min-w-0 text-sm font-semibold text-fg">{title}</h3>
        {subtitle && <span className="min-w-0 text-xs text-muted">{subtitle}</span>}
        <span className="h-px min-w-4 flex-1 bg-line" aria-hidden />
      </header>
      <div className="flex flex-col gap-3">{kids}</div>
    </section>
  );
}

/** A note set apart: a finding, a caution, a risk. */
export function CalloutView({ componentId = '', tone = 'info', title, text }: { componentId?: string; tone?: LayoutTone; title?: string; text: string }) {
  const style = toneStyle[tone];
  const choice = useFigureSelection(componentId, title || text?.slice(0, 64) || '');
  return (
    <div {...figureTarget(choice)}
      className={`flex gap-2.5 rounded-lg border px-3 py-2.5 text-[13px] leading-5 ${style.soft}`}
      style={{ borderColor: `color-mix(in oklab, ${style.edge} 24%, var(--color-line))` }}
    >
      <style.Icon size={16} aria-hidden className={`mt-0.5 shrink-0 ${style.ink}`} />
      <div className="flex min-w-0 flex-col gap-0.5">
        {title && <span className="font-semibold text-fg">{title}</span>}
        <div className="text-fg/90">
          <TextMarkdown markdown={text} />
        </div>
      </div>
    </div>
  );
}

/** The headline of an answer: what is going on in one line, its status, and the figures under it. */
export function SummaryView({ componentId = '', title, text, tone = 'neutral', status, kids, compact }: { componentId?: string; compact?: boolean; title: string; text?: string; tone?: LayoutTone; status?: string; kids: ReactNode[] }) {
  const style = toneStyle[tone];
  const choice = useFigureSelection(componentId, title);
  return (
    <div className="flex flex-col gap-3">
      <div {...figureTarget(choice)} className="flex items-start gap-3">
        <span className={`flex size-9 shrink-0 items-center justify-center rounded-xl ${style.soft} ${style.ink}`}>
          <style.Icon size={18} aria-hidden />
        </span>
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <h2 className="m-0 text-base font-semibold leading-6 text-fg">{title}</h2>
            {status && <span className={`rounded-full px-2 py-px text-[11px] font-medium ${style.soft} ${style.ink}`}>{status}</span>}
          </div>
          {text && (
            <div className="text-[13px] leading-5 text-muted">
              <TextMarkdown markdown={text} />
            </div>
          )}
        </div>
      </div>
      {/* Only direct figures share a strip. Sections and groups use the full reading width. */}
      {compact ? <div className="picus-a2ui-strip flex flex-wrap gap-px picus-a2ui-card">
        {Children.map(kids, child => <div className="flex flex-col">{child}</div>)}
      </div> : kids}
    </div>
  );
}

const tokenClass: Record<TokenKind, string> = {
  keyword: 'text-accent-fg',
  string: 'text-ok',
  number: 'text-warn',
  comment: 'italic text-dim',
};

/** A command, a configuration or a log excerpt, to read and copy. */
export function CodeView({ componentId = '', code, language, title }: { componentId?: string; code: string; language?: string; title?: string }) {
  const { t } = useTranslation('assistant');
  const choice = useFigureSelection(componentId, title || language || t('a2ui.figure.code'));
  return (
    <figure {...figureTarget(choice, undefined, true)} className="m-0 overflow-hidden rounded-xl border border-panel-2 bg-code-bg">
      <figcaption className="flex min-h-9 items-center gap-2 border-b border-panel-2 pl-3 pr-1.5">
        <span className="min-w-0 flex-1 py-1.5 text-[13px] font-medium text-fg">{title}</span>
        {language && <span className="max-w-[35%] font-mono text-[11px] uppercase text-dim">{language}</span>}
        <CopyButton text={code} label={t('a2ui.copyCode')} showText={false} size="sm" />
      </figcaption>
      <pre tabIndex={0} aria-label={title || language || t('a2ui.figure.code')} className="m-0 max-h-80 overflow-auto overscroll-x-contain px-3 focus-visible:-outline-offset-2 py-2.5 font-mono text-xs leading-5 text-code-fg">
        <code>
          {highlight(code, language).map((token, index) =>
            token.kind ? (
              <span key={index} className={tokenClass[token.kind]}>
                {token.text}
              </span>
            ) : (
              token.text
            ),
          )}
        </code>
      </pre>
    </figure>
  );
}

export type StepState = 'done' | 'current' | 'pending' | 'failed';

export interface StepItem {
  title: string;
  detail?: string;
  state?: StepState;
}

const stepMark: Record<StepState, ReactNode> = {
  done: (
    <span className="flex size-5 items-center justify-center rounded-full bg-ok-soft text-ok">
      <Check size={12} strokeWidth={3} aria-hidden />
    </span>
  ),
  current: (
    <span className="flex size-5 items-center justify-center rounded-full bg-accent-soft ring-[3px] ring-accent/15">
      <span className="picus-a2ui-current size-2 rounded-full bg-accent-fg" />
    </span>
  ),
  pending: (
    <span className="flex size-5 items-center justify-center">
      <span className="size-3 rounded-full border-2 border-line-strong" />
    </span>
  ),
  failed: (
    <span className="flex size-5 items-center justify-center rounded-full bg-bad-soft text-bad">
      <X size={12} strokeWidth={3} aria-hidden />
    </span>
  ),
};

/** A procedure and how far it has got. */
export function StepsView({ componentId = '', items }: { componentId?: string; items: StepItem[] }) {
  const { t } = useTranslation('assistant');
  const target = useFigureRows(componentId, t('a2ui.figure.steps'), 'items', items.map((_, i) => i));
  return (
    <ol {...target.frame} className="m-0 flex list-none flex-col px-2 py-1">
      {items.map((item, index) => {
        const state = item.state ?? 'pending';
        return (
          <li key={index} {...target.row(index)} aria-current={state === 'current' ? 'step' : undefined} className="relative flex gap-2.5 pb-3 last:pb-0">
            {index < items.length - 1 && (
              <span className={`absolute bottom-0 left-[9.25px] top-6 w-[1.5px] rounded-full ${state === 'done' ? 'bg-ok/45' : 'bg-line-strong'}`} aria-hidden />
            )}
            <span className="relative mt-px flex shrink-0">{stepMark[state]}</span>
            <div className="flex min-w-0 flex-col gap-0.5 pt-px">
              <span className={`text-[13px] leading-5 ${state === 'pending' ? 'text-muted' : 'font-medium text-fg'} ${state === 'failed' ? 'text-bad-text' : ''}`}>{item.title}</span>
              {item.detail && <span className="text-xs leading-5 text-muted">{item.detail}</span>}
            </div>
          </li>
        );
      })}
    </ol>
  );
}
