import { drawRecord } from './drawing';
import { Check, ChevronDown, CircleAlert, CircleCheck, CircleX, Info, TriangleAlert, X } from 'lucide-react';
import { Fragment, useContext, useEffect, useId, useState, type CSSProperties, type ReactNode } from 'react';
import { FlowRow } from './FlowRow';
import { HasDetailTable, LayoutContext, usePanelState } from './context';
import { SharedNote, SnapshotNote, SourceNote } from './evidence';
import { SourceContext } from './source';
import { groupReadings, type Group } from './reading';
import { useTranslation } from 'react-i18next';
import { CopyButton } from '../ui/CopyButton';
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

function GridView({ columns = 2, kids, mode, inline }: {
  columns?: number; kids: ReactNode[]; mode?: LayoutMode; inline?: boolean;
}) {
  // A nested container may start as a single small plot and become a
  // full-width section as its siblings arrive. Keep the row and cell
  // identities; only their participation in flex layout changes.
  if (inline) return <FlowRow kids={kids} inline />;
  const n = Math.min(Math.max(Math.round(columns), 1), 4);
  return (
    <FlowRow kids={kids} data-plot={mode === 'plot' || mode === 'smallPlot' ? mode : undefined}
      data-compact={mode === 'compact' ? n : undefined} className="picus-a2ui-grid flex min-w-0 flex-wrap gap-3"
      style={{ '--picus-cell': cellBasis(n, mode) } as CSSProperties} />
  );
}

// Fold only the duplicate view. Opening uses the original element (and selection source),
// never a reconstruction from rounded chart labels or a new query.
function MoreEvidence({ children, rows, duplicate, shared, owner }: {
  children: ReactNode; rows?: number; duplicate: boolean; shared: boolean; owner: string;
}) {
  const { t } = useTranslation('assistant');
  const id = useId();
  const [open, setOpen] = usePanelState(owner, 'expanded', false);
  const [mounted, setMounted] = useState(open);

  useEffect(() => {
    if (open) {
      setMounted(true);
      return;
    }
    if (!mounted) return;
    const timer = window.setTimeout(() => setMounted(false), 320);
    return () => window.clearTimeout(timer);
  }, [open, mounted]);

  const showChildren = open || mounted;
  return (
    <div className="min-w-0">
      <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} aria-controls={id}
        className="inline-flex min-h-7 items-center gap-1.5 rounded-md px-1 text-xs font-medium text-accent-fg transition-colors duration-[var(--motion-state,150ms)] hover:bg-accent-soft/60 hover:underline">
        <ChevronDown size={14} aria-hidden className={`transition-transform duration-[var(--motion-state,150ms)] ease-[var(--ease-smooth)] ${open ? 'rotate-180' : ''}`} />
        {duplicate ? t('a2ui.sameView') : rows ? t('a2ui.details', { count: rows }) : t('a2ui.otherView')}
      </button>
      <div
        id={id}
        className="chat-fold"
        data-open={open}
        aria-hidden={!open || undefined}
        inert={!open || undefined}
        onTransitionEnd={event => {
          if (event.target === event.currentTarget && event.propertyName === 'grid-template-rows' && !open) {
            setMounted(false);
          }
        }}
      >
        <div className="min-w-0">
          {showChildren && (
            <div className="pt-1.5">
              <SharedNote.Provider value={shared}>{children}</SharedNote.Provider>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

export function ReadingGroup({ group, kids, ids, shared }: { group: Group; kids: ReactNode[]; ids: string[]; shared: boolean }) {
  // Details can arrive in a later tool call. Keep the original chart at
  // the same position in the tree when the detail toggle is appended.
  const inherited = useContext(HasDetailTable);
  const hasTable = group.more.length ? group.more.some(item => !!item.rows) : inherited;
  return <>
    <HasDetailTable.Provider value={hasTable}>{kids[group.main]}</HasDetailTable.Provider>
    {group.more.map(({ index, rows, duplicate }) =>
      <MoreEvidence key={ids[index]} owner={ids[index]} shared={shared} rows={rows} duplicate={duplicate}>{kids[index]}</MoreEvidence>)}
  </>;
}

function metricStrip(kids: ReactNode[]) {
  return <FlowRow kids={kids} className="picus-a2ui-strip flex flex-wrap gap-px picus-a2ui-card" />;
}

type Lane = { mode: LayoutMode; groups: Group[] };

function runs(groups: Group[], sizes: LayoutMode[]) {
  const lanes: Lane[] = [];
  for (const group of groups) {
    const mode = sizes[group.main];
    const previous = lanes.at(-1);
    if (previous && mode === previous.mode && mode !== 'stack') {
      previous.groups.push(group);
    } else {
      lanes.push({ mode, groups: [group] });
    }
  }
  return lanes;
}

/** Resolve widths from the original definition list, and render SDK handles in exactly the same order. */
export function ReadingFlow({ componentId, definitions, kids, grid, columns }: {
  componentId: string; definitions: unknown; kids: ReactNode[]; grid?: boolean; columns?: number;
}) {
  const { lanes, modes, readings } = useContext(LayoutContext);
  const source = useContext(SourceContext);
  const noteShared = useContext(SharedNote);
  const cells = lanes.get(componentId);
  const mode = modes.get(componentId);
  if (!cells || !Array.isArray(definitions) || definitions.length !== kids.length || cells.length !== kids.length) {
    return grid ? <GridView mode={mode} columns={columns} kids={kids} /> : kids;
  }
  const ids: string[] = definitions;
  const proof = ids.map(id => readings.get(source?.originals.get(id) ?? id));
  const groups = groupReadings(proof);
  const flowGrid = grid && columns !== 1 && cells.every(cell => cell === 'flow');
  return runs(groups, cells).map(lane => {
    const first = lane.groups[0].main;
    const id = ids[first];
    const head = proof[first];
    const common = lane.mode !== 'flow' && lane.groups.length > 1 && head?.note && lane.groups.every(g => proof[g.main]?.note === head.note);
    const entries = lane.groups.map(group => <ReadingGroup key={ids[group.main]} group={group} kids={kids} ids={ids} shared />);
    const metric = lane.mode === 'compact';
    const plot = lane.mode === 'smallPlot' || lane.mode === 'plot';
    const content = metric && !grid ? metricStrip(entries)
      : <GridView mode={lane.mode} columns={columns} kids={entries} inline={!flowGrid && !metric && !plot} />;
    return <Fragment key={id}>
      <SharedNote.Provider value={noteShared || !!common}>{content}</SharedNote.Provider>
      {common && (head.snapshot ? <SnapshotNote evidence={head.snapshot} unit={head.unit} /> : <SourceNote componentId={id} />)}
    </Fragment>;
  });
}

/** A titled part of an interface. */
export function SectionView({ componentId = '', title, subtitle, icon, kids }: { componentId?: string; title: string; subtitle?: string; icon?: string; kids: ReactNode }) {
  const choice = useFigureSelection(componentId, title);
  return (
    <section className="flex flex-col gap-3 pt-1">
      <header {...figureTarget(choice)} className="picus-a2ui-heading flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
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
    <div data-draw-note {...figureTarget(choice)}
      className="relative flex gap-3 overflow-hidden rounded-xl border px-3.5 py-3 pl-4 text-[13px] leading-5"
      style={{
        borderColor: `color-mix(in oklab, ${style.edge} 24%, var(--color-line))`,
        background: `color-mix(in oklab, ${style.edge} 7%, var(--color-panel))`,
      }}
    >
      <span aria-hidden className="pointer-events-none absolute inset-y-0 left-0 w-[3px]" style={{ backgroundColor: style.edge }} />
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
export function SummaryView({ componentId = '', title, text, tone = 'neutral', status, kids }: { componentId?: string; title: string; text?: string; tone?: LayoutTone; status?: string; kids: ReactNode }) {
  const style = toneStyle[tone];
  const choice = useFigureSelection(componentId, title);
  const tinted = tone !== 'neutral';
  const alertPulse = tone === 'warn' || tone === 'bad';
  return (
    <div className="flex flex-col gap-3">
      <div
        {...figureTarget(choice)}
        data-tone={tone}
        className="picus-a2ui-heading picus-a2ui-card picus-a2ui-card--hero relative flex items-start gap-3.5 overflow-hidden px-4 py-3.5"
        style={tinted ? {
          borderColor: `color-mix(in oklab, ${style.edge} 28%, var(--color-line))`,
          background: `linear-gradient(135deg, color-mix(in oklab, ${style.edge} 10%, var(--color-panel)), var(--color-panel) 65%)`,
        } : undefined}
      >
        <span
          className={`flex size-10 shrink-0 items-center justify-center rounded-xl ${style.soft} ${style.ink}`}
          style={{ boxShadow: `inset 0 0 0 1px color-mix(in oklab, ${style.edge} 26%, transparent)` }}
        >
          <style.Icon size={19} aria-hidden />
        </span>
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
            <h2 className="m-0 text-[17px] font-semibold leading-6 tracking-[-0.015em] text-fg">{title}</h2>
            {status && (
              <span
                className={`inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-[11px] font-semibold leading-4 ${style.soft} ${style.ink}`}
                style={{ boxShadow: `inset 0 0 0 1px color-mix(in oklab, ${style.edge} 24%, transparent)` }}
              >
                {alertPulse && <span className="home-pulse size-1.5 shrink-0 rounded-full bg-current" aria-hidden />}
                {status}
              </span>
            )}
          </div>
          {text && (
            <div className="text-[13px] leading-5 text-muted">
              <TextMarkdown markdown={text} />
            </div>
          )}
        </div>
      </div>
      {kids}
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
      <pre data-draw-code tabIndex={0} aria-label={title || language || t('a2ui.figure.code')} className="m-0 max-h-80 overflow-auto overscroll-x-contain px-3 focus-visible:-outline-offset-2 py-2.5 font-mono text-xs leading-5 text-code-fg">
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
          <li key={index} {...drawRecord(index)} {...target.row(index)} aria-current={state === 'current' ? 'step' : undefined} className="relative flex gap-2.5 pb-3 last:pb-0">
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
