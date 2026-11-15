import { ArrowUp, BookOpen, Boxes, Brain, ChartLine, Container, Database, Network, ScrollText, Server, Siren, Square, Wrench, X, type LucideIcon } from 'lucide-react';
import { useLayoutEffect, useState, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import type { PageSubject, SubjectKind } from '../../lib/assistantDock';
import { formatRecent } from '../../lib/format';
import { Badge, Popover, PopoverContent, PopoverTrigger, Tooltip, useKept } from '../../ui';
import { useTimezone } from '../incidents/time';
import { ContextRing } from './ContextRing';
import { ModelPicker } from './ModelPicker';
import { useAssistantTools, type ModelOption } from './api';
import type { ChatVariant } from './Chat';
import type { Reasoning, Usage } from './types';

const chip = 'inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg px-2.5 text-[13px] font-medium motion-fast transition-colors disabled:cursor-not-allowed disabled:opacity-50';

/** The first sentence of a tool's description: enough to know what it is for. */
function firstSentence(text: string): string {
  const match = /^.*?(?:[。！？]|[.!?](?=\s|$))/.exec(text);
  return (match ? match[0] : text).trim();
}

/** The tools the agent may call: all of them read-only. */
function ToolsButton({ useKnowledge }: { useKnowledge: boolean }) {
  const { t } = useTranslation('assistant');
  const [open, setOpen] = useState(false);
  const tools = useAssistantTools(open, useKnowledge);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <Tooltip content={t('tools.open')}>
        <PopoverTrigger asChild>
          <button type="button" aria-label={t('tools.open')} className={`${chip} text-muted hover:bg-panel-2 hover:text-fg data-[state=open]:bg-panel-2 data-[state=open]:text-fg`}>
            <Wrench size={14} aria-hidden />
            <span className="@max-[560px]:hidden">{t('tools.label')}</span>
          </button>
        </PopoverTrigger>
      </Tooltip>
      <PopoverContent side="top" sideOffset={8} className="flex max-h-[min(420px,60vh)] w-[380px] flex-col p-0" onCloseAutoFocus={event => event.preventDefault()}>
        <div className="flex items-center gap-2 border-b border-line px-3.5 py-2.5">
          <span className="font-medium text-fg">{t('tools.title')}</span>
          {tools.data && <span className="tabular-nums text-dim">{tools.data.items.length}</span>}
          <span className="ml-auto">
            <Badge tone="ok">{t('tools.readOnly')}</Badge>
          </span>
        </div>
        <div className="flex flex-col gap-0.5 overflow-y-auto p-1.5">
          {tools.isPending && <p className="m-0 px-2 py-2 text-dim">{t('tools.loading')}</p>}
          {tools.isError && <p role="alert" className="m-0 px-2 py-2 text-bad">{t('tools.failed', { error: tools.error.message })}</p>}
          {tools.data && tools.data.items.length === 0 && <p className="m-0 px-2 py-2 text-dim">{t('tools.empty')}</p>}
          {tools.data?.items.map(tool => (
            <div key={tool.name} className="flex flex-col gap-0.5 rounded-md px-2 py-1.5">
              <span className="font-mono text-[12.5px] font-medium leading-[18px] text-fg">{tool.name}</span>
              <span className="line-clamp-2 text-xs leading-[18px] text-muted" title={tool.description}>
                {firstSentence(tool.description)}
              </span>
            </div>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  );
}

const levels = ['low', 'medium', 'high'] as const;

/**
 * Low / mid / high thinking as one segmented control; nothing picked leaves it to the model, and
 * clicking the picked level again goes back to that. Off (with the reason on hover) when the model
 * cannot take a level.
 */
function ReasoningControl({ value, supported, onChange }: { value: Reasoning; supported: boolean; onChange: (value: Reasoning) => void }) {
  const { t } = useTranslation('assistant');
  const index = levels.indexOf(value as (typeof levels)[number]);
  const hint = !supported ? t('reasoning.unsupported') : value ? t('reasoning.picked', { level: t(`reasoning.${value}`) }) : t('reasoning.auto');
  return (
    <Tooltip content={hint}>
      <div
        role="radiogroup"
        aria-label={t('reasoning.label')}
        aria-disabled={!supported}
        tabIndex={supported ? undefined : 0}
        className={`relative inline-flex h-8 shrink-0 items-center gap-0.5 rounded-lg pl-2 pr-0.5 ${supported ? '' : 'cursor-not-allowed opacity-45'}`}
      >
        <Brain size={14} aria-hidden className={`mr-1 shrink-0 motion-fast transition-colors ${supported && value ? 'text-accent-fg' : 'text-dim'}`} />
        <span className="relative grid grid-cols-3 rounded-md bg-panel-2/60 p-0.5">
          {/* The picked level's backdrop slides between the segments. */}
          <span
            aria-hidden
            className={`absolute inset-y-0.5 left-0.5 w-[calc((100%-4px)/3)] rounded-[5px] bg-line-strong motion-base transition-[transform,opacity] ${index >= 0 && supported ? 'opacity-100' : 'opacity-0'}`}
            style={{ transform: `translateX(${Math.max(index, 0) * 100}%)` }}
          />
          {levels.map(level => (
            <button
              key={level}
              type="button"
              role="radio"
              aria-checked={value === level}
              disabled={!supported}
              onClick={() => onChange(value === level ? '' : level)}
              className={`relative z-10 h-6 min-w-7 rounded-[5px] px-1.5 text-xs font-medium motion-fast transition-colors disabled:cursor-not-allowed ${value === level && supported ? 'text-fg' : 'text-dim hover:text-muted'}`}
            >
              {t(`reasoning.${level}`)}
            </button>
          ))}
        </span>
      </div>
    </Tooltip>
  );
}

function KnowledgeToggle({ value, onChange }: { value: boolean; onChange: (value: boolean) => void }) {
  const { t } = useTranslation('assistant');
  return (
    <Tooltip content={value ? t('knowledge.on') : t('knowledge.off')}>
      <button
        type="button"
        aria-pressed={value}
        onClick={() => onChange(!value)}
        className={`${chip} ${value ? 'bg-accent-soft text-accent-text hover:brightness-125' : 'text-muted hover:bg-panel-2 hover:text-fg'}`}
      >
        <BookOpen size={14} aria-hidden />
        <span className="@max-[560px]:hidden">{t('knowledge.label')}</span>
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
        className={`grid size-8 shrink-0 place-items-center rounded-full motion-base transition-[background-color,color,transform] active:scale-90 disabled:cursor-not-allowed disabled:active:scale-100 ${
          busy ? 'bg-fg text-bg hover:bg-muted' : canSend ? 'bg-accent text-on-accent hover:brightness-110' : 'bg-panel-2 text-dim'
        }`}
      >
        <ArrowUp size={16} strokeWidth={2.4} aria-hidden className={`${layer} ${busy ? 'translate-y-2 scale-50 opacity-0' : ''}`} />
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
function SubjectChip({ subject, onDismiss }: { subject: PageSubject | null; onDismiss?: () => void }) {
  const { t } = useTranslation('assistant');
  const timezone = useTimezone();
  const kept = useKept(subject);
  const shown = subject !== null;
  const Icon = kept ? subjectIcons[kept.kind] : null;
  const kind = kept ? t(`subject.kinds.${kept.kind}`) : '';
  const tooLong = kept?.tooLong ? t('subject.tooLong') : '';
  const range = kept?.range ? t('subject.range', { from: formatRecent(kept.range.from, timezone), to: formatRecent(kept.range.to, timezone) }) : '';
  return (
    <div className="chat-fold" data-open={shown} inert={!shown}>
      <div>
        {kept && Icon && (
          <div className="px-3 pt-2.5">
            <span
              key={`${kept.kind} ${kept.id}`}
              role="group"
              aria-label={`${kind}: ${kept.name}${tooLong ? `. ${tooLong}` : ''}`}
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
                  <span className="shrink-0 text-dim">{kind}</span>
                  <span className={`truncate ${tooLong ? 'text-dim line-through' : 'text-fg'} ${codeKinds.has(kept.kind) ? 'font-mono text-[11.5px]' : 'font-medium'}`}>{kept.name}</span>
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
          </div>
        )}
      </div>
    </div>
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
  missing,
  isAdmin,
  busy,
  draft,
  onDraft,
  inputRef,
  settings,
  onSettings,
  subject = null,
  onDismissSubject,
  usage,
  replied,
  onSend,
  onStop,
}: {
  variant?: ChatVariant;
  models: ModelOption[];
  defaultId: number | null;
  modelsLoading: boolean;
  modelsError: string | undefined;
  /** No model can answer: the input is off. */
  missing: boolean;
  isAdmin: boolean;
  busy: boolean;
  draft: string;
  onDraft: (value: string) => void;
  inputRef: RefObject<HTMLTextAreaElement | null>;
  settings: ComposerSettings;
  onSettings: (next: Partial<ComposerSettings>) => void;
  /** The object the next message carries; shown as a removable chip over the text. */
  subject?: PageSubject | null;
  onDismissSubject?: () => void;
  usage: Usage | undefined;
  replied: boolean;
  onSend: () => void;
  onStop: () => void;
}) {
  const { t } = useTranslation('assistant');
  const model = models.find(item => item.id === settings.modelId);
  const canSend = !missing && !busy && draft.trim() !== '' && settings.modelId !== null;

  // The box grows with the text up to a limit, then scrolls inside.
  useLayoutEffect(() => {
    const element = inputRef.current;
    if (!element) return;
    element.style.height = 'auto';
    element.style.height = `${Math.min(element.scrollHeight, 240)}px`;
  }, [draft, inputRef]);

  return (
    <div className={`relative shrink-0 ${variant === 'panel' ? 'px-3 pb-2' : 'px-6 pb-3'} pt-1 before:pointer-events-none before:absolute before:inset-x-0 before:-top-6 before:h-6 before:bg-linear-to-t before:from-bg before:to-transparent`}>
      <div className="mx-auto flex w-full max-w-[840px] flex-col">
        <div
          className={`flex flex-col rounded-2xl border bg-panel motion-base transition-[border-color,box-shadow] ${
            missing ? 'border-line' : 'border-line-strong focus-within:border-accent-fg/45 focus-within:shadow-[0_0_0_3px_color-mix(in_srgb,var(--color-accent)_14%,transparent)]'
          }`}
          onClick={event => {
            // A click on the card's padding is a click on the text.
            if (event.target === event.currentTarget) inputRef.current?.focus();
          }}
        >
          <SubjectChip
            subject={subject}
            onDismiss={
              onDismissSubject &&
              (() => {
                onDismissSubject();
                inputRef.current?.focus();
              })
            }
          />
          {missing && (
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
              {t('composer.modelsFailed', { error: modelsError })}
            </p>
          )}
          <label className="block px-4 pb-1 pt-3">
            <span className="sr-only">{t('composer.label')}</span>
            <textarea
              ref={inputRef}
              rows={1}
              value={draft}
              disabled={missing}
              placeholder={missing ? t('composer.placeholderOff') : t('composer.placeholder')}
              style={{ outline: 'none' }}
              onChange={event => onDraft(event.target.value)}
              onKeyDown={event => {
                // Enter that confirms an input-method candidate must not send.
                if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && event.keyCode !== 229) {
                  event.preventDefault();
                  if (canSend) onSend();
                }
              }}
              className="block max-h-[240px] min-h-6 w-full resize-none border-0 bg-transparent text-[15px] leading-6 text-fg outline-none [scrollbar-width:thin] placeholder:text-dim disabled:cursor-not-allowed"
            />
          </label>
          <div className="flex items-center gap-1 px-2 pb-2">
            <ModelPicker
              models={models}
              value={settings.modelId}
              defaultId={defaultId}
              loading={modelsLoading}
              disabled={missing || models.length === 0}
              onChange={id => {
                const next = models.find(item => item.id === id);
                // A level the new model cannot take is not kept as if it applied.
                onSettings(next && !next.reasoning ? { modelId: id, reasoning: '' } : { modelId: id });
              }}
              onClosed={() => inputRef.current?.focus()}
            />
            <ReasoningControl value={settings.reasoning} supported={!!model?.reasoning} onChange={reasoning => onSettings({ reasoning })} />
            <span className="mx-1 h-4 w-px shrink-0 bg-line" aria-hidden />
            <KnowledgeToggle value={settings.useKnowledge} onChange={useKnowledge => onSettings({ useKnowledge })} />
            <ToolsButton useKnowledge={settings.useKnowledge} />
            <span className="ml-auto flex items-center gap-1.5">
              <ContextRing usage={usage} capacity={model?.context_window || usage?.context_window || 0} replied={replied} />
              <SendButton busy={busy} canSend={canSend} onSend={onSend} onStop={onStop} />
            </span>
          </div>
        </div>
        <p className={`m-0 ${variant === 'panel' ? 'truncate pt-1.5' : 'pt-2'} text-center text-[11px] leading-4 text-dim`}>{t('page.disclaimer')}</p>
      </div>
    </div>
  );
}
