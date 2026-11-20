import { Bell, Check, CircleDashed, CircleHelp, Clock, Hand, Hourglass, LoaderCircle, Search, ShieldAlert, ShieldCheck, Siren, SkipForward, Sparkles, Split, TriangleAlert, X, type LucideIcon } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { errorText } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import { Badge, type Tone } from '../../ui';
import { useActionName } from '../actions/parts';
import { useIntervalLabel } from '../inspections/parts';
import type { Catalog, Issue, RunStatus, SkillGap, Step, StepStatus, StepType, Trigger, TriggerType } from './api';
import { plainRefs, unary } from './model';

/** Literal class names so Tailwind can see them. */
const typeDot: Record<StepType | 'trigger', string> = {
  trigger: 'bg-wf-trigger',
  query: 'bg-wf-query',
  condition: 'bg-wf-condition',
  ai: 'bg-wf-ai',
  notify: 'bg-wf-notify',
  propose: 'bg-wf-propose',
  wait: 'bg-wf-wait',
};
export const typeText: Record<StepType | 'trigger', string> = {
  trigger: 'text-wf-trigger',
  query: 'text-wf-query',
  condition: 'text-wf-condition',
  ai: 'text-wf-ai',
  notify: 'text-wf-notify',
  propose: 'text-wf-propose',
  wait: 'text-wf-wait',
};

const stepIcons: Record<StepType, LucideIcon> = { query: Search, condition: Split, ai: Sparkles, notify: Bell, propose: ShieldCheck, wait: Hourglass };
export const triggerIcons: Record<TriggerType, LucideIcon> = { manual: Hand, incident: Siren, schedule: Clock };

/** The colored square with the type's icon, at the head of a card or a palette entry. */
export function TypeMark({ type, trigger, size = 'md' }: { type: StepType | 'trigger'; trigger?: TriggerType; size?: 'sm' | 'md' }) {
  const Icon = type === 'trigger' ? triggerIcons[trigger ?? 'manual'] : stepIcons[type];
  return (
    <span aria-hidden className={`relative grid shrink-0 place-items-center rounded-md ${size === 'sm' ? 'size-6' : 'size-7'} ${typeText[type]}`}>
      <span className={`absolute inset-0 rounded-md opacity-15 ${typeDot[type]}`} />
      <Icon size={size === 'sm' ? 13 : 15} strokeWidth={2} className="relative" />
    </span>
  );
}

const runTones: Record<RunStatus, Tone> = { queued: 'neutral', running: 'info', waiting: 'warn', succeeded: 'ok', failed: 'bad', interrupted: 'warn', skipped: 'neutral', cancelled: 'neutral' };

export function RunStatusBadge({ status }: { status: RunStatus }) {
  const { t } = useTranslation('workflows');
  return <Badge tone={runTones[status]}>{t(`runStatus.${status}`)}</Badge>;
}

const stepTones: Record<StepStatus, Tone> = { pending: 'neutral', running: 'info', succeeded: 'ok', failed: 'bad', skipped: 'neutral', waiting_approval: 'warn', unknown: 'warn' };
export const stepStatusIcons: Record<StepStatus, LucideIcon> = {
  pending: CircleDashed, running: LoaderCircle, succeeded: Check, failed: X, skipped: SkipForward, waiting_approval: ShieldAlert, unknown: CircleHelp,
};

export function StepStatusBadge({ status }: { status: StepStatus }) {
  const { t } = useTranslation('workflows');
  return <Badge tone={stepTones[status]}>{t(`stepStatus.${status}`)}</Badge>;
}

/** A run's or a step's reason in words; an unknown code shows as itself. */
export function useReason(): (code: string, params: Record<string, unknown> | null | undefined) => string {
  // The actions namespace holds the words for a refused proposal.
  const { t } = useTranslation(['workflows', 'actions']);
  return (code, params) => {
    if (!code) return '';
    // The approval gate refused the proposal: its own error code says why, in the actions module's words.
    if (code === 'proposal_refused') {
      const refusal = String(params?.code ?? '');
      const detail = refusal ? errorText(`actions.${refusal}`, params, refusal) : '';
      return t('reason.proposal_refused', { detail: detail || t('reason.unknownRefusal') });
    }
    // The AI stopped short: why, in words; a cancelled run gives no reason.
    if (code === 'agent_stopped') {
      const why = String(params?.reason ?? '');
      return why ? t('reason.agent_stopped', { reason: t(`reason.stop.${why}`, { defaultValue: why }) }) : t('reason.agent_cancelled');
    }
    // The model failed: its reason by code (older runs kept the provider's text), or a plain sentence.
    if (code === 'model_error') {
      const why = params?.code ? errorText(String(params.code), (params.params ?? {}) as Record<string, unknown>, '') : String(params?.message ?? '');
      return why ? t('reason.model_error', { message: why }) : t('reason.model_error_generic');
    }
    return t(`reason.${code}`, { ...params, defaultValue: code });
  };
}

export function useIssueText(): (issue: Issue) => string {
  const { t } = useTranslation('workflows');
  return issue => t(`issue.${issue.code}`, { defaultValue: issue.code });
}

/** The trigger in a few words: "手动 · 2 个输入", "事件 · 创建、重新触发 · P1", "每天". */
export function useTriggerSummary(): (trigger: Trigger) => string {
  const { t } = useTranslation('workflows');
  const interval = useIntervalLabel();
  return trigger => {
    if (trigger.type === 'manual') {
      const inputs = trigger.inputs ?? [];
      return inputs.length ? t('trigger.summary.manualInputs', { names: inputs.join(', ') }) : t('trigger.summary.manual');
    }
    if (trigger.type === 'schedule') return t('trigger.summary.schedule', { interval: interval(trigger.interval_minutes ?? 60) });
    const parts = [(trigger.events ?? []).map(event => t(`trigger.event.${event}`)).join(t('list.separator')) || t('trigger.summary.noEvents')];
    if (trigger.severities?.length) parts.push(trigger.severities.join('/'));
    if (trigger.services?.length) parts.push(trigger.services.join(', '));
    return parts.join(' · ');
  };
}

/** "45 秒", "10 分钟", "2 小时". */
export function useSeconds(): (seconds: number) => string {
  const { t } = useTranslation('workflows');
  return seconds => {
    if (seconds >= 3600 && seconds % 3600 === 0) return t('unit.hours', { count: seconds / 3600 });
    if (seconds >= 60 && seconds % 60 === 0) return t('unit.minutes', { count: seconds / 60 });
    return t('unit.seconds', { count: seconds, value: formatNumber(seconds) });
  };
}

const opSigns: Record<string, string> = { eq: '=', ne: '≠', gt: '>', lt: '<' };

/** One line under a step's name on its card: what it is set to do. */
export function useStepSummary(catalog: Catalog | undefined): (step: Step) => string {
  const { t } = useTranslation('workflows');
  const actionName = useActionName();
  const seconds = useSeconds();
  return step => {
    switch (step.type) {
      case 'query': return step.config.tool || t('summary.noTool');
      case 'condition': {
        const { left, op, right } = step.config;
        if (!left) return t('summary.noCondition');
        const sign = opSigns[op] ?? t(`op.${op}`);
        return unary(op) ? `${plainRefs(left)} ${sign}` : `${plainRefs(left)} ${sign} ${plainRefs(right) || '…'}`;
      }
      case 'ai': return step.config.skill ? t('summary.skill', { skill: step.config.skill }) : plainRefs(step.config.prompt.split('\n')[0]) || t('summary.noPrompt');
      case 'notify': {
        const channel = step.config.channel_id ? catalog?.channels.find(item => item.id === step.config.channel_id)?.name ?? `#${step.config.channel_id}` : t('summary.noChannel');
        return step.config.title ? `${channel} · ${plainRefs(step.config.title)}` : channel;
      }
      case 'propose': return step.config.action ? actionName(step.config.action) : t('summary.noAction');
      case 'wait': return t('summary.wait', { duration: seconds(step.config.seconds || 0) });
    }
  };
}

/** How long a run or a step took: "320 ms", "4.2 s", "3 min 05 s". */
export function useElapsed(): (from: string | null, to: string | null) => string {
  const { t } = useTranslation('workflows');
  return (from, to) => {
    if (!from) return '—';
    const ms = Math.max(0, new Date(to ?? Date.now()).getTime() - new Date(from).getTime());
    if (ms < 1000) return t('unit.ms', { value: formatNumber(ms) });
    if (ms < 60_000) return t('unit.s', { value: formatNumber(ms / 1000, { maximumFractionDigits: 1 }) });
    const minutes = Math.floor(ms / 60_000);
    if (minutes < 60) return t('unit.ms2', { minutes, seconds: String(Math.floor((ms % 60_000) / 1000)).padStart(2, '0') });
    return t('unit.hm', { hours: Math.floor(minutes / 60), minutes: String(minutes % 60).padStart(2, '0') });
  };
}

/** What the skill of an AI step asks for that the step cannot give it, as the server codes it (skills.Gap). */
export function SkillGaps({ gaps }: { gaps: SkillGap[] | null | undefined }) {
  const { t, i18n } = useTranslation('workflows');
  if (!gaps?.length) return null;
  const list = new Intl.ListFormat(i18n.language, { style: 'short', type: 'conjunction' });
  return (
    <ul role="note" className="ui-reveal m-0 flex list-none flex-col gap-1 p-0 text-xs leading-5 text-warn">
      {gaps.map(gap => {
        const tools = Array.isArray(gap.params?.tools) ? list.format(gap.params.tools.map(String)) : '';
        return (
          <li key={gap.code} className="flex items-start gap-1.5">
            <TriangleAlert size={12} aria-hidden className="mt-1 shrink-0" />
            <span>{t(`skillGap.${gap.code}`, { ...gap.params, tools, defaultValue: gap.code })}</span>
          </li>
        );
      })}
    </ul>
  );
}
