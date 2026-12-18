import { Ban, ChevronRight, CircleCheck, CircleHelp, CircleX, LoaderCircle } from 'lucide-react';
import { useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatClock } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { FailedCount, Fold, seconds, Spin, ThoughtBlock, useFoldOpen, useOpenPref, type LoadThinking } from '../assistant/ActivityBlock';
import { callsDuration, failedStep, groupTurns, stepFailureReason, type Turn } from '../assistant/activity';
import { Steps, stepDuration, type LoadStep } from '../assistant/StepRow';
import { useToolDisplayName } from '../assistant/toolDisplay';
import type { Step } from '../assistant/types';
import { EvidenceDialog, type EvidenceItem } from '../evidence/EvidenceDrawer';
import { extractPrimaryQuery, extractTargetObject } from '../evidence/sourceLink';
import { evidenceRecord } from './reportEvidence';

function CallRow({ step, onInspect }: { step: Step; onInspect: (step: Step) => void }) {
  const { t } = useTranslation('assistant');
  const toolDisplay = useToolDisplayName();
  const timezone = useTimezone();
  const running = step.status === 'running';
  const failed = failedStep(step);
  const line = failed ? stepFailureReason(step, step.result) : step.summary;
  const target = extractPrimaryQuery(step.name, step.arguments, null)?.text || extractTargetObject(step.arguments);
  const Icon = running ? LoaderCircle : step.status === 'denied' ? Ban : failed ? CircleX : step.status === 'ok' ? CircleCheck : CircleHelp;
  const name = toolDisplay(step.name);
  return (
    <button type="button" className="process-call" disabled={running} onClick={() => onInspect(step)} aria-haspopup="dialog">
      <span role="img" aria-label={t(`steps.${step.status}`, { defaultValue: step.status })} className="mt-0.5 shrink-0">
        <Icon size={14} aria-hidden className={running ? 'motion-safe:animate-spin text-accent-fg' : failed ? 'text-bad' : step.status === 'ok' ? 'text-ok' : 'text-muted'} />
      </span>
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="flex items-baseline gap-2">
          <span className="max-w-full truncate font-semibold" title={step.name}>{name}</span>
          {target && <code className="min-w-0 flex-1 truncate text-dim">{target}</code>}
        </span>
        {line && <span className={`line-clamp-2 [overflow-wrap:anywhere] ${failed ? 'text-bad-text' : 'text-muted'}`}>{line}</span>}
        {(step.truncated || step.concluded || !!step.redacted) && (
          <span className="flex flex-wrap gap-x-2 text-dim">
            {step.truncated && <span className="text-warn">{t('steps.truncated')}</span>}
            {step.concluded && <span>{t('steps.concluded')}</span>}
            {!!step.redacted && <span title={t('steps.redactedHint')}>{t('steps.redacted', { count: step.redacted })}</span>}
          </span>
        )}
      </span>
      <span className="process-call-time">
        <time dateTime={step.started_at} title={formatClock(step.started_at, timezone, true)}>{formatClock(step.started_at, timezone)}</time>
        {!running && <span>{stepDuration(step.duration_ms)}</span>}
      </span>
      <ChevronRight size={14} aria-hidden className="mt-0.5 shrink-0 text-dim" />
    </button>
  );
}

interface TurnProps {
  turn: Turn;
  compact: boolean;
  nested: Step[];
  running: boolean;
  loadStep?: LoadStep;
  onInspect: (step: Step) => void;
}

function TurnCalls({ turn, nested, running, compact, loadStep, onInspect }: TurnProps) {
  const { t } = useTranslation('assistant');
  const { t: tr } = useTranslation('investigate');
  const toolDisplay = useToolDisplayName();
  const timezone = useTimezone();
  const timeline = useMemo(() => ({ timezone }), [timezone]);
  const [pref] = useOpenPref();
  const failed = turn.calls.filter(failedStep);
  const [open, toggle] = useFoldOpen(`turn:${turn.calls[0].id}`, running || pref || (turn.calls.length <= 8 && (compact || failed.length > 0)));
  const [onlyFailed, setOnlyFailed] = useState(false);
  const canFilter = !running && failed.length > 0 && failed.length < turn.calls.length;
  const calls = canFilter && onlyFailed ? failed : turn.calls;
  const rows = () => (
    <div className="process-calls">
      {calls.map(step => step.kind === 'delegate'
        ? <Steps key={step.id} timeline={timeline} steps={[step, ...nested]} parent={null} loadStep={loadStep} />
        : <CallRow key={step.id} step={step} onInspect={onInspect} />)}
    </div>
  );
  if (compact && turn.calls.length <= 8 && !canFilter) return rows();
  const duration = callsDuration(turn.calls);
  const names = !open ? [...new Set(turn.calls.map(step => toolDisplay(step.name, step.kind === 'delegate')))].join(' · ') : '';
  return (
    <Fold
      className="investigation-turn"
      open={open}
      onToggle={toggle}
      head={(
        <>
          {running && <Spin />}
          <span className="shrink-0 tabular-nums">{t('activity.calls', { count: turn.calls.length })}</span>
          <FailedCount count={failed.length} />
          {duration !== null && <span className="shrink-0 tabular-nums">· {seconds(duration)}</span>}
          {names && <span className="min-w-0 flex-1 truncate text-muted" title={names}>{names}</span>}
        </>
      )}
      side={open && canFilter && (
        <button type="button" className="investigation-only-failed" aria-pressed={onlyFailed} onClick={() => setOnlyFailed(value => !value)}>
          {tr('onlyFailedCalls')}
        </button>
      )}
    >
      {rows}
    </Fold>
  );
}

interface TurnsProps {
  steps: Step[];
  active: boolean;
  retrying?: boolean;
  loadStep?: LoadStep;
  loadThinking?: LoadThinking;
}

export function ProcessTurns({ steps, active, retrying, loadStep, loadThinking }: TurnsProps) {
  const { t } = useTranslation('assistant');
  const turns = groupTurns(steps);
  const nested = steps.filter(step => step.parent_step_id != null);
  const [item, setItem] = useState<EvidenceItem | null>(null);
  const list = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  useLayoutEffect(() => {
    const body = list.current?.closest('.investigation-dialog-body');
    if (!body || !active) return;
    if (follow.current) body.scrollTop = body.scrollHeight;
    const onScroll = () => { follow.current = body.scrollHeight - body.scrollTop - body.clientHeight < 40; };
    body.addEventListener('scroll', onScroll);
    return () => body.removeEventListener('scroll', onScroll);
  }, [active, steps]);

  function inspect(step: Step) {
    const ref = step.ref || `#${step.seq}`;
    const needsDetail = !step.result || (step.concluded && !step.full_result);
    setItem({
      ...evidenceRecord(ref, step),
      loadFull: needsDetail && loadStep ? async () => evidenceRecord(ref, await loadStep(step.id)) : undefined,
    });
  }

  const thinking = active && !retrying && steps.some(step => step.kind === 'model' && step.status === 'running')
    && !steps.some(step => step.kind !== 'model' && step.status === 'running');
  return (
    <>
      <div ref={list} className="process-turns">
        {turns.map(turn => {
          const model = turn.model;
          const output = model && (model.text.trim() !== '' || model.status === 'error' || !!model.retries);
          const stored = !active && loadThinking && model && (model.thought || (model.usage?.thinking_tokens ?? 0) > 0);
          if (!output && !stored && !turn.calls.length && !turn.steers.length) return null;
          return (
            <div key={turn.key} className="flex min-w-0 flex-col gap-1">
              {stored && <ThoughtBlock thought={{ tools: 0, texts: 0, text: '', started: 0, ended: 0, stepId: model.id }} load={loadThinking} />}
              {output && <Steps steps={[model]} parent={null} turnErrors />}
              {turn.calls.length > 0 && (
                <TurnCalls turn={turn} compact={active || steps.length <= 16} nested={nested} loadStep={loadStep} onInspect={inspect}
                  running={active && turn.calls.some(step => step.status === 'running')} />
              )}
              {turn.steers.length > 0 && <Steps steps={turn.steers} parent={null} />}
            </div>
          );
        })}
        {thinking && (
          <div role="status" className="ui-reveal flex min-h-7 items-center gap-2 px-2 text-xs text-muted">
            <Spin />{t('activity.thinking')}
          </div>
        )}
      </div>
      <EvidenceDialog item={item} onClose={() => setItem(null)} />
    </>
  );
}
