import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { FailedCount, Fold, seconds, Spin, ThoughtBlock, useFoldOpen, useOpenPref, type LoadThinking } from '../assistant/ActivityBlock';
import { callsDuration, failedStep, groupTurns, type Thought, type Turn } from '../assistant/activity';
import { Steps, type LoadStep } from '../assistant/StepRow';
import { useToolDisplayName } from '../assistant/toolDisplay';
import type { Step } from '../assistant/types';

/** Open short investigations and failed calls immediately. Long histories keep their per-turn folds. */
function TurnCalls({ turn, nested, running, compact, loadStep }: { turn: Turn; compact: boolean; nested: Step[]; running: boolean; loadStep?: LoadStep }) {
  const { t } = useTranslation('assistant');
  const toolDisplay = useToolDisplayName();
  const timezone = useTimezone();
  const timeline = useMemo(() => ({ timezone }), [timezone]);
  const [pref] = useOpenPref();
  const { t: tr } = useTranslation('investigate');
  const failed = turn.calls.filter(failedStep);
  const [open, toggle] = useFoldOpen(`turn:${turn.calls[0].id}`, running || pref || (turn.calls.length <= 8 && (compact || failed.length > 0)));
  const [onlyFailed, setOnlyFailed] = useState(false);
  const canFilter = !running && failed.length > 0 && failed.length < turn.calls.length;
  const calls = canFilter && onlyFailed ? failed : turn.calls;
  const current = [...turn.calls].reverse().find(step => step.status === 'running');
  const duration = callsDuration(turn.calls);
  const names = !open && !current
    ? [...new Set(turn.calls.map(step => toolDisplay(step.name, step.kind === 'delegate')))].join(' · ')
    : '';
  const head = (
    <>
      {current && <Spin />}
      {current && <span className="min-w-0 truncate text-muted">{t(current.kind === 'delegate' ? 'activity.delegating' : 'activity.calling', { name: toolDisplay(current.name, current.kind === 'delegate') })}</span>}
      <span className="shrink-0 tabular-nums">{current && '· '}{t('activity.calls', { count: turn.calls.length })}</span>
      <FailedCount count={failed.length} />
      {duration !== null && <span className="shrink-0 tabular-nums">· {seconds(duration)}</span>}
      {names && <span className="min-w-0 flex-1 truncate text-muted" title={names}>{names}</span>}
    </>
  );
  return (
    <Fold
      className="investigation-turn"
      open={open}
      onToggle={toggle}
      head={head}
      side={open && canFilter && (
        <button
          type="button"
          className="investigation-only-failed"
          aria-pressed={onlyFailed}
          onClick={() => setOnlyFailed(value => !value)}
        >
          {tr('onlyFailedCalls')}
        </button>
      )}
    >
      {() => (
        <div className="mt-1 flex flex-col gap-2.5">
          <Steps timeline={timeline} steps={nested.length > 0 ? [...calls, ...nested] : calls} parent={null} loadStep={loadStep} />
        </div>
      )}
    </Fold>
  );
}

const thought = (model: Step | null): Thought | null =>
  model && (model.thought || (model.usage?.thinking_tokens ?? 0) > 0) ? { tools: 0, texts: 0, text: '', started: 0, ended: 0, stepId: model.id } : null;

/**
 * An investigation's steps by model turn: each turn's thinking folds above what the model wrote, the
 * calls of each finished turn fold into one line, and what a person added comes after them. While the
 * run is going, its latest turn is open, and a turning line stands for the model thinking between calls.
 */
export function ProcessTurns({ steps, active, loadStep, loadThinking }: { steps: Step[]; active: boolean; loadStep?: LoadStep; loadThinking?: LoadThinking }) {
  const { t } = useTranslation('assistant');
  const turns = groupTurns(steps);
  const nested = steps.filter(step => (step.parent_step_id ?? null) !== null);
  const latest = turns[turns.length - 1];
  // A turn that only called tools has no text of its own; one with nothing at all is left out.
  const silent = (model: Step | null) => !model || (model.text.trim() === '' && model.status !== 'error' && !(model.retries ?? 0));
  // The model is thinking while no call runs: its own step shows as running from before it answers.
  const thinking = active && !steps.some(step => step.status === 'running' && step.kind !== 'model');
  return (
    <div className="flex flex-col gap-3">
      {turns.filter(turn => !silent(turn.model) || thought(turn.model) || turn.calls.length > 0 || turn.steers.length > 0).map(turn => (
        <div key={turn.key} className="flex flex-col gap-1.5">
          {loadThinking && thought(turn.model) && <ThoughtBlock thought={thought(turn.model)!} load={loadThinking} />}
          {!silent(turn.model) && <Steps steps={[turn.model!]} parent={null} turnErrors />}
          {turn.calls.length > 0 && (
            <TurnCalls turn={turn} compact={turns.length === 1} nested={nested} loadStep={loadStep} running={active && (turn === latest || turn.calls.some(step => step.status === 'running'))} />
          )}
          {turn.steers.length > 0 && <Steps steps={turn.steers} parent={null} />}
        </div>
      ))}
      {thinking && (
        <div role="status" className="ui-reveal flex min-h-7 items-center gap-2 text-[13px] leading-5">
          <Spin />
          <span className="text-muted">{t('activity.thinking')}</span>
        </div>
      )}
    </div>
  );
}
