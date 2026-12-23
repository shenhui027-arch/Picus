import { PopoverAnchor } from '@radix-ui/react-popover';
import { ArrowUp, BookOpen, Boxes, ChartLine, Container, CornerDownRight, Database, Network, Quote, ScrollText, Server, Siren, Square, Table2, Undo2, Wrench, X, type LucideIcon } from 'lucide-react';
import { useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import type { PageSubject, SubjectKind, TrendAttachment } from '../../lib/assistantDock';
import { formatClock, formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Popover, Tooltip, useKept } from '../../ui';
import type { PageTemplate } from '../reports/types';
import { ContextRing } from './ContextRing';
import { ModelPicker } from './ModelPicker';
import { filterTemplates, SlashTemplateMenu, TemplateChip, TemplateToolbarButton } from './TemplatePicker';
import type { ModelOption } from './api';
import { maxFollowups } from '../../genui/selection';
import { followupKey, type FollowupRef, type FollowupSelection } from '../../genui/followup';
import type { ChatVariant } from './Chat';
import { originGroupCount } from './draft';
import type { Reasoning, Usage } from './types';

const chip = 'inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg px-2.5 text-[13px] font-medium motion-fast transition-colors disabled:cursor-not-allowed disabled:opacity-50';

/** The next step after a failed read, inline after its message. */
function RetryLink({ onClick }: { onClick: () => void }) {
  const { t } = useTranslation('assistant');
  return (
    <button type="button" onClick={onClick} className="font-medium text-accent-fg hover:underline">
      {t('page.retry')}
    </button>
  );
}

function KnowledgeToggle({ value, disabled, onChange }: { value: boolean; disabled?: boolean; onChange: (value: boolean) => void }) {
  const { t } = useTranslation('assistant');
  const button = (
    <button
      type="button"
      disabled={disabled}
      aria-label={t('knowledge.label')}
      aria-pressed={value}
      onClick={() => onChange(!value)}
      className={`${chip} ${value && !disabled ? 'bg-accent-soft text-accent-text hover:bg-accent-soft/75' : 'text-muted hover:bg-panel-2 hover:text-fg disabled:hover:bg-transparent'}`}
    >
      <BookOpen size={14} aria-hidden />
      <span className="@max-[560px]:hidden">{t('knowledge.label')}</span>
    </button>
  );
  if (disabled) return button;
  return <Tooltip content={value ? t('knowledge.on') : t('knowledge.off')}>{button}</Tooltip>;
}

/** While a reply is written, text in the box can be added to it: the run takes it between its tool calls. */
function SteerButton({ onSteer }: { onSteer: () => void }) {
  const { t } = useTranslation('assistant');
  return (
    <Tooltip content={t('composer.steerHint')}>
      <button
        type="button"
        aria-label={t('composer.steer')}
        onClick={onSteer}
        className="ui-reveal flex h-8 shrink-0 items-center gap-1 rounded-full border border-line-strong px-2.5 text-[13px] text-fg motion-base transition-[background-color,transform] hover:bg-panel-2 active:scale-95"
      >
        <CornerDownRight size={14} aria-hidden />
        {t('composer.steer')}
      </button>
    </Tooltip>
  );
}

/** Send and stop share one place: the icon turns into the other, the fill follows. */
function SendButton({ busy, canSend, onSend, onStop }: { busy: boolean; canSend: boolean; onSend: () => void; onStop: () => void }) {
  const { t } = useTranslation('assistant');
  const label = busy ? t('composer.stop') : t('composer.send');
  const layer = 'col-start-1 row-start-1 motion-base transition-[opacity,transform]';
  return (
    <Tooltip content={busy ? label : t('composer.sendHint')}>
      <button
        type="button"
        aria-label={label}
        disabled={!busy && !canSend}
        onClick={busy ? onStop : onSend}
        className={`grid size-9 shrink-0 place-items-center rounded-xl motion-base transition-[background-color,color,transform] active:scale-90 disabled:cursor-not-allowed disabled:active:scale-100 ${
          busy ? 'bg-fg text-bg hover:bg-muted' : canSend ? 'bg-accent text-on-accent hover:brightness-110' : 'bg-panel-2 text-dim'
        }`}
      >
        <ArrowUp size={18} strokeWidth={2.4} aria-hidden className={`${layer} ${busy ? 'translate-y-2 scale-50 opacity-0' : ''}`} />
        <Square size={11} fill="currentColor" strokeWidth={0} aria-hidden className={`${layer} ${busy ? '' : 'rotate-45 scale-50 opacity-0'}`} />
      </button>
    </Tooltip>
  );
}

const subjectIcons: Record<SubjectKind, LucideIcon> = {
  service: Boxes,
  incident: Siren,
  device: Server,
  topology_node: Network,
  kube_workload: Container,
  middleware: Database,
  log_query: ScrollText,
  metric_query: ChartLine,
};

/** Kinds whose name is code (a query), set in the monospace face. */
const codeKinds = new Set<SubjectKind>(['log_query', 'metric_query']);

/**
 * The object the next message carries, as a chip over the text; removable. It folds open and shut
 * rather than popping, and keeps showing the last object while it folds away.
 */
function SubjectChip({ subject, previous, onDismiss, trailing }: { subject: PageSubject | null; previous: boolean; onDismiss?: () => void; trailing?: ReactNode }) {
  const { t } = useTranslation('assistant');
  const timezone = useTimezone();
  const kept = useKept(subject);
  const shown = subject !== null;
  const open = shown || Boolean(trailing);
  const Icon = kept ? subjectIcons[kept.kind] : null;
  const kind = kept ? t(`subject.kinds.${kept.kind}`) : '';
  const label = previous ? t('subject.previous', { kind }) : kind;
  const tooLong = kept?.tooLong ? t('subject.tooLong') : '';
  const range = kept?.range ? t('subject.range', { from: formatRecent(kept.range.from, timezone), to: formatRecent(kept.range.to, timezone) }) : '';
  const showKeptChip = Boolean(kept && Icon && (shown || !trailing));
  return (
    <div className="chat-fold" data-open={open} inert={!open}>
      <div>
        {(showKeptChip || trailing) && (
          <div className="flex flex-wrap items-center gap-1.5 px-3 pt-2.5">
            {showKeptChip && kept && Icon && (
              <span
                key={`${kept.kind} ${kept.id}`}
                role="group"
                aria-label={`${label}: ${kept.name}${tooLong ? `. ${tooLong}` : ''}`}
                className={`ui-swap inline-flex h-6 max-w-full items-center gap-1.5 rounded-md border ${tooLong ? 'border-warn/50' : 'border-line'} bg-panel-2/70 pl-2 pr-0.5 text-xs leading-4`}
              >
                <Icon size={13} aria-hidden className={`shrink-0 ${tooLong ? 'text-warn' : 'text-accent-fg'}`} />
                <Tooltip
                  content={
                    <span className="flex flex-col gap-0.5">
                      <span className="break-all">{kept.name}</span>
                      {range && <span className="text-muted">{range}</span>}
                      {tooLong && <span className="text-warn">{tooLong}</span>}
                    </span>
                  }
                >
                  <span className="flex min-w-0 items-center gap-1.5">
                    <span className="shrink-0 text-dim">{label}</span>
                    <span className={`truncate ${tooLong ? 'text-dim line-through' : 'text-fg'} ${codeKinds.has(kept.kind) ? 'font-mono text-xs' : 'font-medium'}`}>{kept.name}</span>
                  </span>
                </Tooltip>
                {onDismiss && (
                  <Tooltip content={t('subject.remove')}>
                    <button
                      type="button"
                      aria-label={t('subject.remove')}
                      onClick={onDismiss}
                      className="grid size-5 shrink-0 place-items-center rounded text-dim motion-fast transition-colors hover:bg-line hover:text-fg"
                    >
                      <X size={12} aria-hidden />
                    </button>
                  </Tooltip>
                )}
              </span>
            )}
            {trailing}
          </div>
        )}
      </div>
    </div>
  );
}

function SelectionChip({ selection, clear }: { selection: FollowupSelection | TrendAttachment; clear: () => void }) {
  const { t } = useTranslation('assistant');
  const ref = 'ref' in selection ? selection.ref : undefined;
  const Icon = { table: Table2, chart: ChartLine, component: Boxes, message: Quote }[ref?.kind ?? 'chart'];
  const summary = [selection.label, selection.detail].filter(Boolean).join(' · ');
  const source = 'report' in selection ? [t('followup.report', selection.report), selection.report.key, summary].join(' · ')
    : 'page' in selection ? [t('followup.page'), selection.page.scope, selection.page.subject?.name, summary,
      formatClock(selection.page.captured_ms, selection.page.timezone, true), selection.page.timezone].filter(Boolean).join(' · ')
    : [t(`followup.${selection.ref.kind}`, { message: selection.ref.message_id, component: selection.ref.component_id }),
      selection.ref.step_id && t('followup.step', { id: selection.ref.step_id }), summary,
      selection.ref.field && t(`followup.fields.${selection.ref.field}`),
      selection.ref.rows && t('followup.rows', { rows: selection.ref.rows.map(row => row + 1).join(', ') })].filter(Boolean).join(' · ');
  return (
    <span className="ui-swap inline-flex min-h-6 max-w-full items-center gap-1.5 rounded-md border border-line bg-panel-2/70 pl-2 pr-0.5 text-xs">
      <Icon size={13} aria-hidden className="shrink-0 text-selection-ink" />
      {ref && <span className="shrink-0 tabular-nums text-muted">#{ref.message_id}</span>}
      <Tooltip content={<span className="block max-h-[40dvh] overflow-auto whitespace-pre-wrap [overflow-wrap:anywhere]">{source}</span>}>
        <span tabIndex={0} className="min-w-0 truncate font-medium">{summary}</span>
      </Tooltip>
      <Tooltip content={t('followup.remove')}>
        <button type="button" aria-label={t('followup.remove')} aria-description={summary} onClick={clear}
          className="motion-fast grid size-6 shrink-0 place-items-center rounded text-muted transition-colors hover:bg-line hover:text-fg">
          <X size={12} aria-hidden />
        </button>
      </Tooltip>
    </span>
  );
}

export interface ComposerSettings {
  modelId: number | null;
  reasoning: Reasoning;
  useKnowledge: boolean;
}

/** The input at the bottom of the page: the text, then model, thinking, knowledge and tools, and on the right the context ring and send / stop. */
export function Composer({
  variant = 'page',
  models,
  defaultId,
  modelsLoading,
  modelsError,
  onRetryModels,
  missing,
  empty = false,
  hideDisclaimer = false,
  isAdmin,
  busy,
  draft,
  onDraft,
  inputRef,
  settings,
  onSettings,
  subject = null,
  lastSubject = null,
  onDismissSubject,
  selections,
  trends,
  onRemoveTrend,
  selectionOverflow,
  selectionTooLarge,
  onRemoveSelection,
  onClearSelections,
  onUndoSelection,
  templates,
  template = null,
  onTemplateChange,
  usage,
  replied,
  onSend,
  onStop,
  onSteer,
  onOpenTools,
}: {
  variant?: ChatVariant;
  models: ModelOption[];
  defaultId: number | null;
  modelsLoading: boolean;
  modelsError: string | undefined;
  onRetryModels: () => void;
  /** No model can answer: the input is off. */
  missing: boolean;
  /** Whether the conversation has no messages yet (the main stage already states why no model can answer). */
  empty?: boolean;
  /** The page shows the model notice itself (the centred welcome puts it at the foot of the page). */
  hideDisclaimer?: boolean;
  isAdmin: boolean;
  busy: boolean;
  draft: string;
  onDraft: (value: string) => void;
  inputRef: RefObject<HTMLTextAreaElement | null>;
  settings: ComposerSettings;
  onSettings: (next: Partial<ComposerSettings>) => void;
  /** The object the next message carries; shown as a removable chip over the text. */
  subject?: PageSubject | null;
  lastSubject?: PageSubject | null;
  onDismissSubject?: () => void;
  selections?: FollowupSelection[];
  trends?: TrendAttachment[];
  onRemoveTrend?: (key: string) => void;
  selectionOverflow?: boolean;
  selectionTooLarge?: boolean;
  onRemoveSelection?: (ref: FollowupRef) => void;
  onClearSelections?: () => void;
  onUndoSelection?: () => void;
  templates?: PageTemplate[];
  template?: PageTemplate | null;
  onTemplateChange?: (template: PageTemplate | null) => void;
  usage: Usage | undefined;
  replied: boolean;
  onSend: () => void;
  onStop: () => void;
  /** Adds the text in the box to the reply being written; absent where that cannot be done. */
  onSteer?: () => void;
  onOpenTools: () => void;
}) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');
  const [tplPopoverOpen, setTplPopoverOpen] = useState(false);
  const [slashIndex, setSlashIndex] = useState(0);
  const [dismissedDraft, setDismissedDraft] = useState<string | null>(null);
  const slashMenuId = useId();
  const sources = useRef<HTMLDivElement>(null);
  const count = (selections?.length ?? 0) + (trends?.length ?? 0);
  useLayoutEffect(() => {
    const list = sources.current;
    if (!list || !count) return;
    list.scrollTop = list.scrollHeight;
    // Let the fold animate from its last height without retaining removed selections.
    list.style.setProperty('--last-height', `${list.offsetHeight}px`);
  }, [count]);

  const model = models.find(item => item.id === settings.modelId);
  const capacity = model ? model.context_window : (usage?.context_window ?? 0);
  const canSend = !missing && !busy && !selectionTooLarge && draft.trim() !== '' && settings.modelId !== null;
  const canSteer = busy && onSteer !== undefined && draft.trim() !== '';

  const slashMatch =
    !missing && !busy && onTemplateChange && templates && templates.length > 0 && dismissedDraft !== draft
      ? /^\/([^\s]*)$/.exec(draft)
      : null;
  const slashOpen = slashMatch !== null;
  const slashQuery = slashMatch?.[1] ?? '';
  const slashMatches = useMemo(
    () => (slashOpen && templates ? filterTemplates(templates, slashQuery, tReports) : []),
    [slashOpen, slashQuery, templates, tReports],
  );
  const clampedSlashIdx = slashMatches.length > 0 ? Math.min(slashIndex, slashMatches.length - 1) : 0;

  function pickSlashTemplate(tpl: PageTemplate) {
    onTemplateChange?.(tpl);
    onDraft('');
    setSlashIndex(0);
    setDismissedDraft(null);
    inputRef.current?.focus();
  }

  // Browsers with content sizing track line wraps and the welcome/chat switch
  // themselves. Never pin the welcome minimum to an empty conversation field.
  useLayoutEffect(() => {
    const element = inputRef.current;
    if (!element || CSS.supports('field-sizing', 'content')) return;
    const fit = () => {
      element.style.removeProperty('height');
      if (draft) element.style.height = `${element.scrollHeight}px`;
    };
    fit();
    if (!draft) return;
    let width = element.clientWidth;
    const resize = new ResizeObserver(() => {
      if (width === element.clientWidth) return;
      width = element.clientWidth;
      fit();
    });
    resize.observe(element);
    return () => resize.disconnect();
  }, [draft, inputRef, empty, variant]);

  const undo = onUndoSelection && (
    <Tooltip content={t('followup.undo')}>
      <button type="button" onClick={onUndoSelection} aria-label={t('followup.undo')}
        className="motion-fast flex size-7 shrink-0 items-center justify-center rounded text-muted transition-colors hover:bg-panel-2 hover:text-fg">
        <Undo2 size={14} aria-hidden />
      </button>
    </Tooltip>
  );

  return (
    <div className="assistant-compose">
      <Popover open={slashOpen} onOpenChange={open => { if (!open) setDismissedDraft(draft); }}>
        <PopoverAnchor virtualRef={inputRef} />
        <SlashTemplateMenu
          id={slashMenuId}
          templates={slashMatches}
          activeIndex={clampedSlashIdx}
          selectedKey={template?.key}
          onHover={setSlashIndex}
          onSelect={pickSlashTemplate}
        />
      </Popover>
      <div
        className="assistant-composer"
        data-disabled={missing || undefined}
        onClick={event => {
          // A click on the card's padding is a click on the text.
          if (event.target === event.currentTarget) inputRef.current?.focus();
        }}
      >
        <SubjectChip
          subject={subject ?? lastSubject}
          previous={!subject && !!lastSubject}
          onDismiss={
            subject && onDismissSubject ?
            (() => {
              onDismissSubject();
              inputRef.current?.focus();
            }) : undefined
          }
          trailing={template && (
            <TemplateChip template={template} onDismiss={onTemplateChange && (() => {
              onTemplateChange(null);
              inputRef.current?.focus();
            })} />
          )}
        />
        {trends && count > 1 && (
          <p className="m-0 px-3.5 pt-2.5 text-xs leading-4 tabular-nums text-muted">
            {t('drawer.sourceGroups', { groups: originGroupCount([...trends, ...(selections?.map(item => item.ref) ?? [])]), count })}
          </p>
        )}
        <div className="chat-fold" data-open={count > 0} inert={!count}>
          <div>
            <div className="flex min-w-0 items-start gap-2 px-3 pt-2.5">
              <div ref={sources} aria-label={count ? t('followup.count', { count }) : undefined} role={count ? 'group' : undefined}
                className="flex max-h-[min(84px,16dvh)] min-w-0 flex-1 flex-wrap gap-1 overflow-y-auto overscroll-contain p-0.5 empty:h-(--last-height) [scrollbar-width:thin]">
                {selections?.map(item => (
                  <SelectionChip key={followupKey(item.ref)} selection={item} clear={() => onRemoveSelection?.(item.ref)} />
                ))}
                {trends?.map(item => (
                  <SelectionChip key={`trend:${item.key}`} selection={item} clear={() => onRemoveTrend?.(item.key)} />
                ))}
              </div>
              {count > 0 && undo}
              {count > 1 && (
                <button type="button" onClick={onClearSelections}
                  className="motion-fast min-h-7 shrink-0 rounded px-1 text-xs tabular-nums text-muted transition-colors hover:bg-panel-2 hover:text-fg">
                  {t('followup.clear', { count })}
                </button>
              )}
            </div>
          </div>
        </div>
        {selectionOverflow && <p role="alert" className="m-0 px-4 pt-1 text-xs text-warn">{t('followup.limit', { count: maxFollowups })}</p>}
        {busy && onSteer && (
          <div role="status" className="ui-reveal flex items-center gap-2 border-b border-panel-2 bg-bg/40 px-4 py-1.5 text-[11.5px] text-muted">
            <span aria-hidden className="home-pulse size-1.5 shrink-0 rounded-full bg-accent-fg" />
            <span className="truncate">{t('composer.steerBanner')}</span>
          </div>
        )}
        {missing && !empty && (
          <p role="status" className="m-0 px-4 pt-3 text-[13px] leading-5 text-warn">
            {isAdmin ? (
              <>
                {t('composer.noModel')} ·{' '}
                <Link to="/settings/models" className="font-medium text-accent-fg hover:underline">
                  {t('composer.setup')}
                </Link>
              </>
            ) : (
              t('composer.askAdmin')
            )}
          </p>
        )}
        {modelsError && !missing && (
          <p role="alert" className="m-0 px-4 pt-3 text-[13px] leading-5 text-bad">
            {t('composer.modelsFailed', { error: modelsError })} · <RetryLink onClick={onRetryModels} />
          </p>
        )}
        <label className="assistant-field">
          <span className="sr-only">{t('composer.label')}</span>
          <textarea
            ref={inputRef}
            aria-controls={slashOpen ? slashMenuId : undefined}
            aria-activedescendant={slashOpen && slashMatches.length > 0 ? `${slashMenuId}-${clampedSlashIdx}` : undefined}
            rows={1}
            value={draft}
            disabled={missing}
            placeholder={missing ? t('composer.placeholderOff') : busy && onSteer ? t('composer.placeholderSteer') : t(count ? 'followup.placeholder' : 'composer.placeholder')}
            style={{ outline: 'none' }}
            onChange={event => {
              setDismissedDraft(null);
              setSlashIndex(0);
              onDraft(event.target.value);
            }}
            onKeyDown={event => {
              if (slashOpen && !event.nativeEvent.isComposing && event.keyCode !== 229) {
                if (event.key === 'Escape') {
                  event.preventDefault();
                  setDismissedDraft(draft);
                  return;
                }
                if (slashMatches.length > 0) {
                  if (event.key === 'ArrowDown') {
                    event.preventDefault();
                    setSlashIndex(idx => (idx + 1) % slashMatches.length);
                    return;
                  }
                  if (event.key === 'ArrowUp') {
                    event.preventDefault();
                    setSlashIndex(idx => (idx - 1 + slashMatches.length) % slashMatches.length);
                    return;
                  }
                  if (event.key === 'Tab' || (event.key === 'Enter' && !event.shiftKey)) {
                    event.preventDefault();
                    pickSlashTemplate(slashMatches[clampedSlashIdx]);
                    return;
                  }
                }
              }
              // Enter that confirms an input-method candidate must not send.
              if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && event.keyCode !== 229) {
                event.preventDefault();
                if (canSend) onSend();
                else if (canSteer) onSteer?.();
              }
            }}
            className="block min-h-6 w-full resize-none border-0 bg-transparent text-[15px] leading-6 text-fg outline-none [scrollbar-width:thin] placeholder:text-dim disabled:cursor-not-allowed"
          />
        </label>
        <div className="assistant-toolbar">
          <ModelPicker
            models={models}
            value={settings.modelId}
            defaultId={defaultId}
            loading={modelsLoading}
            failed={modelsError !== undefined}
            disabled={missing || models.length === 0}
            reasoning={model?.reasoning ? settings.reasoning : ''}
            onChange={id => {
              const next = models.find(item => item.id === id);
              // An effort the new model does not offer is not kept as if it applied.
              const keeps = !!next?.reasoning && (settings.reasoning === '' || next.reasoning_levels.includes(settings.reasoning));
              onSettings(keeps ? { modelId: id } : { modelId: id, reasoning: '' });
            }}
            onReasoning={reasoning => onSettings({ reasoning })}
            onClosed={() => inputRef.current?.focus()}
          />
          <span className="mx-1 h-4 w-px shrink-0 bg-line" aria-hidden />
          <KnowledgeToggle value={settings.useKnowledge} disabled={missing} onChange={useKnowledge => onSettings({ useKnowledge })} />
          <Tooltip content={t('tools.open')} disabled={missing}>
            <button type="button" onClick={onOpenTools} disabled={missing} aria-label={t('tools.open')} className={`${chip} text-muted hover:bg-panel-2 hover:text-fg`}>
              <Wrench size={14} aria-hidden />
              <span className="@max-[560px]:hidden">{t('tools.label')}</span>
            </button>
          </Tooltip>
          {templates && templates.length > 0 && onTemplateChange && (
            <TemplateToolbarButton
              templates={templates}
              selected={template}
              disabled={missing || busy}
              open={tplPopoverOpen}
              onOpenChange={setTplPopoverOpen}
              onSelect={tpl => {
                onTemplateChange(tpl);
                inputRef.current?.focus();
              }}
            />
          )}
          <span className="ml-auto flex items-center gap-1.5">
            {count === 0 && undo}
            {(usage !== undefined || (!missing && capacity > 0)) && (
              <ContextRing usage={usage} capacity={capacity} replied={replied} />
            )}
            {canSteer && <SteerButton onSteer={() => onSteer?.()} />}
            <SendButton busy={busy} canSend={canSend} onSend={onSend} onStop={onStop} />
          </span>
        </div>
      </div>
      {!hideDisclaimer && <p className={`m-0 ${variant === 'panel' ? 'truncate pt-1.5' : 'pt-2'} text-center text-xs leading-4 text-dim`}>{t('page.disclaimer')}</p>}
    </div>
  );
}
