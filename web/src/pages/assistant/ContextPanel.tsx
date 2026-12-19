import { useQuery } from '@tanstack/react-query';
import { ChevronRight, Shrink } from 'lucide-react';
import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime, formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { fullTokens } from '../../lib/tokens';
import { Badge, Button, Drawer, Expand, StackBar, Tooltip, type ChartSegment } from '../../ui';
import { useSkills } from '../skills/api';
import { fetchStep, useAssistantTools } from './api';
import { contextParts } from './ContextRing';
import type { ShownMessage } from './MessageList';
import { ModelCalls } from './ModelCalls';
import { stepDuration } from './StepRow';
import { useToolDisplayName } from './toolDisplay';
import type { Step, Usage } from './types';

interface DetailsProps {
  usage?: Usage;
  capacity: number;
  messages: ShownMessage[];
  hasMore: boolean;
  useKnowledge: boolean;
  canCompact: boolean;
  compacting: boolean;
  onCompact: () => void;
  toolsRequest: number;
}

function Fold({ title, hint, reveal = 0, defaultOpen = false, children }: { title: string; hint?: string; reveal?: number; defaultOpen?: boolean; children: ReactNode }) {
  const id = useId();
  const [open, setOpen] = useState(defaultOpen || !!reveal);
  const trigger = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!reveal) return;
    setOpen(true);
    const frame = requestAnimationFrame(() => {
      trigger.current?.focus({ preventScroll: true });
      trigger.current?.scrollIntoView({ block: 'start' });
    });
    return () => cancelAnimationFrame(frame);
  }, [reveal]);
  return (
    <section className="px-1.5">
      <button type="button" ref={trigger} aria-controls={id} aria-expanded={open} onClick={() => setOpen(!open)}
        className="motion-fast flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left transition-colors hover:bg-panel-2">
        <span className="flex-1 text-fg">{title}</span>
        {hint}
        <ChevronRight size={13} aria-hidden className={`motion-base shrink-0 text-dim transition-transform ${open ? 'rotate-90' : ''}`} />
      </button>
      <Expand open={open} id={id}><div className="px-2.5 pb-2">{children}</div></Expand>
    </section>
  );
}

/** Only the last measured context can be divided into parts. A selected model may have a different window. */
export function contextBreakdown(usage: Usage | undefined, capacity: number) {
  const used = usage && usage.context_tokens > 0 ? usage.context_tokens : undefined;
  const remaining = used !== undefined && capacity > 0 ? Math.max(0, capacity - used) : undefined;
  const parts = contextParts.map(({ key, color }) => ({ key, color, value: usage?.parts?.[key] ?? 0 }));
  // The server floors each of the four byte shares to whole tokens. Keep the original counts.
  const sum = parts.reduce((n, p) => n + p.value, 0);
  const consistent = usage?.parts && used !== undefined && sum <= used && used - sum < parts.length;
  return { used, remaining, parts: consistent ? parts : [] };
}

function WindowUsage({ usage, capacity, replied }: Pick<DetailsProps, 'usage' | 'capacity'> & { replied: boolean }) {
  const { t } = useTranslation('assistant');
  const { used, remaining, parts } = contextBreakdown(usage, capacity);
  const segments: ChartSegment[] = parts.map(({ key, value, color }) => ({ label: t(`usage.parts.${key}`), value, color }));
  if (used !== undefined && !segments.length) segments.push({ label: t('usage.used'), value: used, color: 'var(--color-series-1)' });
  if (remaining !== undefined) segments.push({ label: t('context.remaining'), value: remaining, color: 'var(--color-line-strong)' });
  return (
    <section className="px-4 pt-1 pb-3">
      <div className="flex items-baseline justify-between gap-2 text-sm">
        <strong className="font-medium text-fg">{t('usage.used')} {used !== undefined && capacity > 0 && formatPercent(used / capacity)}</strong>
        <span>{used === undefined ? '—' : t('context.tokens', { value: fullTokens(used) })}</span>
      </div>
      {segments.length
        ? <StackBar segments={segments} className="mt-1.5 mb-2 h-1!" />
        : <div aria-hidden className="mt-1.5 mb-2 h-1 rounded-full bg-panel-2" />}
      <div className="flex justify-between gap-2">
        <span className="font-medium text-fg">{t('context.window')}</span>
        <span>{capacity > 0 ? t('context.tokens', { value: fullTokens(capacity) }) : t('usage.unknown')}</span>
      </div>
      {used === undefined ? (
        <p className="m-0 mt-1">{t(replied ? 'usage.noUsage' : 'usage.notYet')}</p>
      ) : (
        <>
          <p className="m-0 mt-2 mb-1">{t(parts.length ? 'context.estimate' : 'context.last')}</p>
          <dl className="m-0 grid grid-cols-[minmax(0,1fr)_auto_auto] items-baseline gap-x-3 gap-y-1">
            {segments.map(({ label, value, color }, i) => (
              <div key={label} className="contents">
                <dt className={`flex items-center gap-2 ${i === segments.length - 1 && remaining !== undefined ? 'mt-2' : ''}`}>
                  <span className="size-2.5 shrink-0 rounded-sm" style={{ background: color }} aria-hidden />{label}
                </dt>
                <dd className="m-0 text-right">{fullTokens(value)}</dd>
                <dd className="m-0 text-right text-fg">{capacity > 0 ? formatPercent(value / capacity) : '—'}</dd>
              </div>
            ))}
          </dl>
        </>
      )}
      {usage?.truncated_history && <p className="m-0 mt-1 text-warn">{t('usage.truncated')}</p>}
    </section>
  );
}

function ToolCalls({ calls }: { calls: Step[] }) {
  const { t } = useTranslation('assistant');
  const toolName = useToolDisplayName();
  const [selected, setSelected] = useState<number>();
  const current = calls.find(call => call.id === selected);
  const detail = useQuery({
    queryKey: ['assistant', 'step', selected],
    queryFn: () => fetchStep(selected!),
    enabled: !!current && current.status !== 'running',
    staleTime: Infinity,
    retry: false,
  });
  return calls.map(call => {
    const expanded = selected === call.id;
    const step = expanded ? detail.data ?? call : call;
    const status = call.status === 'ok' || call.status === 'running' || call.status === 'denied' ? call.status : 'error';
    return (
      <div key={call.id}>
        <button type="button" className="motion-fast flex w-full justify-between gap-2 rounded-md px-1 py-1 text-left transition-colors hover:bg-panel-2"
          aria-expanded={expanded} onClick={() => setSelected(expanded ? undefined : call.id)}>
          <span className="min-w-0 truncate" title={call.name}>{toolName(call.name)}</span>
          <span className={`shrink-0 ${status === 'error' || status === 'denied' ? 'text-bad-text' : ''}`}>{t(`steps.${status}`)}</span>
        </button>
        {expanded && (
          <div className="ui-reveal rounded-md bg-panel-2 p-2">
            {step.status !== 'running' && stepDuration(step.duration_ms)}
            {step.truncated && <span className="ml-1 text-warn">{t('steps.truncated')}</span>}
            {detail.isError && <p className="m-0 text-warn">{t('context.stepFailed')}</p>}
            {step.arguments != null && step.name !== 'show_ui' && (
              <pre className="my-1 max-h-48 overflow-auto whitespace-pre-wrap break-all font-mono">{JSON.stringify(step.arguments, null, 2)}</pre>
            )}
            <p className="m-0">{step.error || step.summary}</p>
          </div>
        )}
      </div>
    );
  });
}

function Catalog({ useKnowledge, toolsRequest }: Pick<DetailsProps, 'useKnowledge' | 'toolsRequest'>) {
  const { t } = useTranslation('assistant');
  const toolName = useToolDisplayName();
  const tools = useAssistantTools(true, useKnowledge);
  const skills = useSkills();
  const catalog = skills.data?.items;
  return (
    <>
      <Fold title={t('tools.label')} hint={tools.data && t('context.available', { count: tools.data.items.length })} reveal={toolsRequest}>
        {tools.data && <div className="flex items-center justify-between gap-2">{t('tools.title')}<Badge tone="ok">{t('tools.readOnly')}</Badge></div>}
        {tools.isPending && t('tools.loading')}
        {tools.isError && <div role="alert">{t('tools.failed', { error: tools.error.message })} <Button size="sm" onClick={() => void tools.refetch()}>{t('steps.retry')}</Button></div>}
        {tools.data?.items.length === 0 && t('tools.empty')}
        {tools.data?.items.map(item => (
          <div key={item.name} className="pt-2">
            <div className="font-medium text-fg" title={item.name}>{toolName(item.name)}</div>
            {item.description}
          </div>
        ))}
      </Fold>
      <Fold title={t('context.skills')} hint={catalog && t('context.enabled', { count: catalog.filter(s => s.enabled).length, total: catalog.length })}>
        {skills.isPending && t('tools.loading')}
        {skills.isError && <div role="alert">{skills.error.message} <Button size="sm" onClick={() => void skills.refetch()}>{t('steps.retry')}</Button></div>}
        {catalog?.length === 0 && t('context.noSkills')}
        {catalog?.map(item => (
          <div key={item.name} className="pt-2">
            <div className="font-medium text-fg" title={item.name}>{item.display_title || item.title || item.name}</div>
            {!item.enabled && <div className="text-warn">{t('context.disabled')}</div>}
            <Tooltip content={item.display_description || item.description}>
              <span className="line-clamp-2">{item.display_description || item.description}</span>
            </Tooltip>
          </div>
        ))}
      </Fold>
    </>
  );
}

function ContextDetails({ usage, capacity, messages, hasMore, canCompact, compacting, onCompact, useKnowledge, toolsRequest }: DetailsProps) {
  const { t } = useTranslation('assistant');
  const timezone = useTimezone();
  const latest = [...messages].reverse().find(({ message }) => message.role === 'assistant' && (message.run_id || message.model_name || message.status === 'streaming'))?.message;
  const calls = messages.flatMap(({ message }) => message.steps?.filter(step => step.kind === 'tool') ?? []);
  const summary = usage?.compaction;
  const hasTotalUsage = Boolean(usage && (usage.input_tokens > 0 || usage.output_tokens > 0 || summary));
  return (
    <div className="py-2 text-xs leading-5 text-muted tabular-nums [overflow-wrap:anywhere]">
      <WindowUsage usage={usage} capacity={capacity} replied={!!latest} />
      {(summary || canCompact) && (
        <section className="mx-4 border-y border-line py-2">
          <div className="flex items-center justify-between gap-1">
            <span>{summary ? t('context.summarized', { id: summary.upto_message_id }) : t('context.noSummary')}</span>
            <Button size="sm" disabled={!canCompact || compacting} onClick={onCompact}>
              <Shrink size={13} aria-hidden />{t(compacting ? 'compaction.running' : 'compaction.action')}
            </Button>
          </div>
          {summary && (
            <div className="mt-1">
              <time dateTime={summary.at}>{formatDateTime(summary.at, timezone)}</time>
              <div>{fullTokens(summary.tokens_before)} → {t('context.tokens', { value: fullTokens(summary.summary_tokens) })}</div>
            </div>
          )}
        </section>
      )}
      <Fold title={t('context.total')} defaultOpen={hasTotalUsage}>
        <div className="flex justify-between">{t('usage.input')}<span>{usage ? fullTokens(usage.input_tokens) : '—'}</span></div>
        <div className="flex justify-between">{t('usage.output')}<span>{usage ? fullTokens(usage.output_tokens) : '—'}</span></div>
        {summary && <>
          <div className="flex justify-between">{t('context.summaryInput')}<span>{fullTokens(summary.spent_input_tokens)}</span></div>
          <div className="flex justify-between">{t('context.summaryOutput')}<span>{fullTokens(summary.spent_output_tokens)}</span></div>
        </>}
        <ModelCalls steps={latest?.steps ?? []} />
      </Fold>
      {calls.length > 0 && (
        <Fold title={t('context.calls')} hint={String(calls.length)} defaultOpen>
          {hasMore && <p className="m-0 mb-1">{t('context.loadedOnly')}</p>}
          <ToolCalls calls={calls} />
        </Fold>
      )}
      <Catalog useKnowledge={useKnowledge} toolsRequest={toolsRequest} />
    </div>
  );
}

export function ContextPanel({ open, overlay, onClose, ...props }: DetailsProps & { open: boolean; overlay: boolean; onClose: () => void }) {
  const { t } = useTranslation('assistant');
  const title = t('context.title');
  const [mounted, setMounted] = useState(open && !overlay);
  if (open && !overlay && !mounted) setMounted(true);
  useEffect(() => {
    if (open || !mounted) return;
    // A hidden tab or a change to the drawer layout can skip transitionend.
    const timer = window.setTimeout(() => setMounted(false), 400);
    return () => window.clearTimeout(timer);
  }, [open, mounted]);
  if (overlay) return (
    <Drawer open={open} title={title} width="w-[min(340px,100vw)]" onClose={onClose}>
      <ContextDetails {...props} />
    </Drawer>
  );
  return (
    <aside
      aria-label={title}
      inert={!open}
      className={`motion-slow shrink-0 overflow-hidden bg-panel transition-[width,opacity] ${open ? 'w-[300px] opacity-100' : 'w-0 opacity-0'}`}
      onTransitionEnd={event => {
        if (!open && event.target === event.currentTarget) setMounted(false);
      }}
    >
      {mounted && (
        <div className="flex h-full w-[300px] flex-col border-l border-line">
          <h2 className="m-0 flex h-14 shrink-0 items-center border-b border-line px-4 text-sm font-semibold">{title}</h2>
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
            <ContextDetails {...props} />
          </div>
        </div>
      )}
    </aside>
  );
}
