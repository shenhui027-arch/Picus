import { useTranslation } from 'react-i18next';
import { Chevron, FailedCount, Fold, seconds, Spin, useFoldOpen, useOpenPref } from '../assistant/ActivityBlock';
import { callsDuration, failedStep, groupTurns, type Turn } from '../assistant/activity';
import { Steps } from '../assistant/StepRow';
import type { Step } from '../assistant/types';

/** The calls of one turn, folded once the turn is over; the one still running stays open. */
function TurnCalls({ turn, nested, running }: { turn: Turn; nested: Step[]; running: boolean }) {
  const { t } = useTranslation('assistant');
  const [pref] = useOpenPref();
  const [open, toggle] = useFoldOpen(`turn:${turn.calls[0].id}`, running || pref);
  const failed = turn.calls.filter(failedStep).length;
  const current = [...turn.calls].reverse().find(step => step.status === 'running');
  const duration = callsDuration(turn.calls);
  const head = current ? (
    <>
      <Spin />
      <span role="status" className="min-w-0 truncate text-muted">{t(current.kind === 'delegate' ? 'activity.delegating' : 'activity.calling', { name: current.name })}</span>
      <span className="shrink-0 tabular-nums">· {t('activity.calls', { count: turn.calls.length })}</span>
      <FailedCount count={failed} />
    </>
  ) : (
    <>
      <Chevron open={open} />
      <span className="shrink-0 tabular-nums">{t('activity.calls', { count: turn.calls.length })}</span>
      <FailedCount count={failed} />
      {duration !== null && <span className="shrink-0 tabular-nums">· {seconds(duration)}</span>}
    </>
  );
  return (
    <Fold open={open} onToggle={toggle} head={head}>
      {() => (
        <div className="mt-1 flex flex-col gap-2.5">
          <Steps steps={nested.length > 0 ? [...turn.calls, ...nested] : turn.calls} parent={null} />
        </div>
      )}
    </Fold>
  );
}

/**
 * An investigation's steps by model turn: what the model wrote stays in view, the calls of each
 * finished turn fold into one line. While the run is going, its latest turn is open.
 */
export function ProcessTurns({ steps, active }: { steps: Step[]; active: boolean }) {
  const turns = groupTurns(steps);
  const nested = steps.filter(step => (step.parent_step_id ?? null) !== null);
  const latest = turns[turns.length - 1];
  // A turn that only called tools has no text of its own; one with nothing at all is left out.
  const silent = (model: Step | null) => !model || (model.text.trim() === '' && model.status !== 'error' && !(model.retries ?? 0));
  return (
    <div className="flex flex-col gap-3">
      {turns.filter(turn => !silent(turn.model) || turn.calls.length > 0 || turn.after.length > 0).map(turn => (
        <div key={turn.key} className="flex flex-col gap-1.5">
          {!silent(turn.model) && <Steps steps={[turn.model!]} parent={null} turnErrors />}
          {turn.calls.length > 0 && (
            <TurnCalls turn={turn} nested={nested} running={active && (turn === latest || turn.calls.some(step => step.status === 'running'))} />
          )}
          {turn.after.length > 0 && <Steps steps={turn.after} parent={null} />}
        </div>
      ))}
    </div>
  );
}
