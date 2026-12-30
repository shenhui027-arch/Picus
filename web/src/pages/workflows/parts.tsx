import { Bell, Check, CircleDashed, CircleHelp, Clock, Hand, Hourglass, LayoutTemplate, LoaderCircle, Search, ShieldAlert, ShieldCheck, Siren, SkipForward, Sparkles, Split, TriangleAlert, X, type LucideIcon } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { errorText } from '../../lib/api';
import { formatClock, formatNumber } from '../../lib/format';
import { useCanOperate, useTimezone } from '../../lib/session';
import { Badge, StaleStrip, type Tone } from '../../ui';
import { McpArguments } from '../actions/McpCall';
import { isMcp, RiskBadge, useActionName } from '../actions/parts';
import { useIntervalLabel } from '../inspections/parts';
import { useCustomTemplates, usePageTemplates, usePersonalTemplates } from '../reports/api';
import { usePageLabels } from '../reports/labels';
import { customTemplateToPageTemplate, resolvePersonalTemplate } from '../reports/templatePreview';
import type { CustomTemplate, PageTemplate, PersonalTemplate, TemplateScope } from '../reports/types';
import type { Catalog, Issue, ProposeConfig, RunStatus, SkillGap, Step, StepStatus, StepType, Trigger, TriggerType } from './api';
import { plainRefs, unary } from './model';

/** Literal class names so Tailwind can see them. */
const typeDot: Record<StepType | 'trigger', string> = {
  trigger: 'bg-wf-trigger',
  query: 'bg-wf-query',
  condition: 'bg-wf-condition',
  ai: 'bg-wf-ai',
  page: 'bg-wf-page',
  notify: 'bg-wf-notify',
  propose: 'bg-wf-propose',
  wait: 'bg-wf-wait',
};
export const typeText: Record<StepType | 'trigger', string> = {
  trigger: 'text-wf-trigger',
  query: 'text-wf-query',
  condition: 'text-wf-condition',
  ai: 'text-wf-ai',
  page: 'text-wf-page',
  notify: 'text-wf-notify',
  propose: 'text-wf-propose',
  wait: 'text-wf-wait',
};

const stepIcons: Record<StepType, LucideIcon> = { query: Search, condition: Split, ai: Sparkles, page: LayoutTemplate, notify: Bell, propose: ShieldCheck, wait: Hourglass };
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

export function RefreshWarning({ query }: { query: { dataUpdatedAt: number; refetch: () => Promise<unknown> } }) {
  const { t } = useTranslation('workflows');
  const timezone = useTimezone();
  return (
    <StaleStrip
      message={t('refreshFailed', { time: formatClock(query.dataUpdatedAt, timezone, true) })}
      onRetry={() => void query.refetch()} retryLabel={t('retry')}
    />
  );
}

export function RunStatusBadge({ status }: { status: RunStatus }) {
  const { t } = useTranslation('workflows');
  return <Badge tone={runTones[status]}>{t(`runStatus.${status}`)}</Badge>;
}

export interface ResolvedTemplateEntry {
  template: PageTemplate;
  sampleKey: string;
  isPersonal: boolean;
  isCustom?: boolean;
  scope?: TemplateScope;
  title: string;
  summary: string;
}

/** Shared catalog of preset + custom + legacy personal report templates for workflow configuration and validation. */
export function useWorkflowReportTemplates() {
  const { t: tReports } = useTranslation('reports');
  const presetsQuery = usePageTemplates();
  const customQuery = useCustomTemplates();
  const personalsQuery = usePersonalTemplates();
  const presets = presetsQuery.data?.items ?? [];
  const rawCustoms = customQuery.data?.items ?? [];
  const rawPersonals = personalsQuery.data?.items ?? [];
  const isPending = presetsQuery.isPending || customQuery.isPending || personalsQuery.isPending;
  const isError = presetsQuery.isError || customQuery.isError || personalsQuery.isError;

  return useMemo(() => {
    const byKey = new Map<string, ResolvedTemplateEntry>();
    const templatesMap = new Map<string, PageTemplate>();
    const customs: { custom: CustomTemplate; resolved: PageTemplate; baseTitle: string }[] = [];
    const personals: { personal: PersonalTemplate; resolved: PageTemplate; baseTitle: string }[] = [];

    for (const tpl of presets) {
      const title = tReports(`templates.titles.${tpl.key}`, { defaultValue: tpl.title || tpl.key });
      const summary = tReports(`templates.summaries.${tpl.key}`, { defaultValue: tpl.purpose || title });
      byKey.set(tpl.key, { template: tpl, sampleKey: tpl.key, isPersonal: false, title, summary });
      templatesMap.set(tpl.key, tpl);
    }

    const customIds = new Set<string>();
    for (const custom of rawCustoms) {
      customIds.add(String(custom.id));
      const resolved = customTemplateToPageTemplate(custom, presets);
      if (!resolved) continue;
      const baseKey = custom.base_template_key || custom.template_key;
      const baseTitle = baseKey ? (byKey.get(baseKey)?.title ?? baseKey) : '';
      const sampleKey = baseKey || custom.key;
      const summary = custom.description?.trim() || baseTitle || custom.name;
      customs.push({ custom, resolved, baseTitle });
      byKey.set(custom.key, {
        template: resolved,
        sampleKey,
        isPersonal: custom.scope === 'personal',
        isCustom: true,
        scope: custom.scope,
        title: custom.name,
        summary,
      });
      templatesMap.set(custom.key, resolved);
    }

    for (const personal of rawPersonals) {
      const match = /^(?:personal:|personal-)(\d+)$/.exec(personal.key);
      if (match && customIds.has(match[1])) continue;
      const resolved = resolvePersonalTemplate(personal, presets);
      if (!resolved) continue;
      const baseTitle = byKey.get(personal.template_key)?.title ?? personal.template_key;
      personals.push({ personal, resolved, baseTitle });
      byKey.set(personal.key, {
        template: resolved,
        sampleKey: personal.template_key,
        isPersonal: true,
        title: personal.name,
        summary: baseTitle,
      });
      templatesMap.set(personal.key, resolved);
    }

    return {
      presets,
      customs,
      personals,
      byKey,
      templatesMap: isPending || isError ? undefined : templatesMap,
      isPending,
      isError,
    };
  }, [presets, rawCustoms, rawPersonals, isPending, isError, tReports]);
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
    if (code === 'page_invalid') {
      const list = Array.isArray(params?.issues) ? params.issues : [];
      const first = list[0] as { code?: string; hint?: string } | undefined;
      if (first?.code) {
        const msg = t(`issue.${first.code}`, { defaultValue: first.hint || first.code });
        return list.length > 1
          ? t('reason.page_invalid_multi', { first: msg, count: list.length })
          : t('reason.page_invalid_one', { detail: msg });
      }
      return t('reason.page_invalid');
    }
    return t(`reason.${code}`, { ...params, defaultValue: code });
  };
}

export function useIssueText(): (issue: Issue) => string {
  const { t } = useTranslation('workflows');
  const { resolveLabel } = usePageLabels();
  return issue => {
    if (issue.hint && (issue.code === 'template_slot_required' || issue.code === 'template_slot_mismatch')) {
      const slot = issue.hint.startsWith('pages.') ? resolveLabel(issue.hint) : issue.hint;
      return t(`issue.${issue.code}_named`, {
        slot,
        defaultValue: `${t(`issue.${issue.code}`, { defaultValue: issue.code })}: ${slot}`,
      });
    }
    return t(`issue.${issue.code}`, { defaultValue: issue.hint || issue.code });
  };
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
    if (trigger.type === 'schedule') {
      if (trigger.cron?.trim()) {
        return trigger.timezone?.trim()
          ? t('trigger.summary.cronTz', { cron: trigger.cron.trim(), timezone: trigger.timezone.trim() })
          : t('trigger.summary.cron', { cron: trigger.cron.trim() });
      }
      return t('trigger.summary.schedule', { interval: interval(trigger.interval_minutes ?? 60) });
    }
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

/** Show the saved write proposal without routing it through the device action editor. */
export function McpProposal({ config }: { config: ProposeConfig }) {
  const { t } = useTranslation('workflows');
  const canOperate = useCanOperate();
  return (
    <div className="flex min-w-0 flex-col gap-2 text-[13px] leading-5 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="font-medium">{t('propose.mcpTool')}</span>
        <RiskBadge risk="high" />
      </div>
      <code className="font-mono text-xs text-code-fg">{config.mcp_tool || '—'}</code>
      {canOperate ? (
        <>
          <McpArguments call={{ arguments: config.mcp_arguments ?? {} }} className="max-h-[240px]" />
          <div>
            <span className="font-medium">{t('propose.reason')}</span>
            <p className="m-0 whitespace-pre-wrap">{config.reason || '—'}</p>
          </div>
        </>
      ) : <p className="m-0 text-muted">{t('propose.mcpHidden')}</p>}
    </div>
  );
}

/** One line under a step's name on its card: what it is set to do. */
export function useStepSummary(catalog: Catalog | undefined): (step: Step) => string {
  const { t } = useTranslation('workflows');
  const actionName = useActionName();
  const seconds = useSeconds();
  const { byKey } = useWorkflowReportTemplates();
  return step => {
    switch (step.type) {
      case 'query': return step.config.tool || t('summary.noTool');
      case 'condition': {
        const { left, op, right } = step.config;
        if (!left) return t('summary.noCondition');
        const sign = opSigns[op] ?? t(`op.${op}`);
        return unary(op) ? `${plainRefs(left)} ${sign}` : `${plainRefs(left)} ${sign} ${plainRefs(right) || '…'}`;
      }
      case 'ai': {
        const base = step.config.skill ? t('summary.skill', { skill: step.config.skill }) : plainRefs(step.config.prompt.split('\n')[0]) || t('summary.noPrompt');
        if (!step.config.page) return base;
        const tplTitle = step.config.page.template_key ? (byKey.get(step.config.page.template_key)?.title ?? step.config.page.template_key) : t('ai.autoTemplate');
        return `${tplTitle} · ${base}`;
      }
      case 'page': {
        const key = step.config.template_key;
        if (!key) return t('summary.noTemplate');
        const title = byKey.get(key)?.title ?? key;
        const bound = Object.keys(step.config.bindings ?? {}).length;
        return bound > 0 ? t('summary.pageSlots', { template: title, count: bound }) : title;
      }
      case 'notify': {
        const channel = step.config.channel_id ? catalog?.channels.find(item => item.id === step.config.channel_id)?.name ?? `#${step.config.channel_id}` : t('summary.noChannel');
        return step.config.title ? `${channel} · ${plainRefs(step.config.title)}` : channel;
      }
      case 'propose':
        if (isMcp(step.config)) return step.config.mcp_tool || t('propose.mcpTool');
        return step.config.action ? actionName(step.config.action) : t('summary.noAction');
      case 'wait': return t('summary.wait', { duration: seconds(step.config.seconds || 0) });
    }
  };
}

/** Formats a duration in milliseconds: "320 ms", "4.2 s", "3 min 05 s". */
export function useFormatDurationMs(): (ms: number | null | undefined) => string {
  const { t } = useTranslation('workflows');
  return ms => {
    if (ms === null || ms === undefined || !Number.isFinite(ms)) return '—';
    const clamped = Math.max(0, Math.round(ms));
    if (clamped < 1000) return t('unit.ms', { value: formatNumber(clamped) });
    if (clamped < 60_000) return t('unit.s', { value: formatNumber(clamped / 1000, { maximumFractionDigits: 1 }) });
    const minutes = Math.floor(clamped / 60_000);
    if (minutes < 60) return t('unit.ms2', { minutes, seconds: String(Math.floor((clamped % 60_000) / 1000)).padStart(2, '0') });
    return t('unit.hm', { hours: Math.floor(minutes / 60), minutes: String(minutes % 60).padStart(2, '0') });
  };
}

/** How long a run or a step took: "320 ms", "4.2 s", "3 min 05 s". */
export function useElapsed(): (from: string | null, to: string | null) => string {
  const formatMs = useFormatDurationMs();
  return (from, to) => {
    if (!from) return '—';
    const ms = Math.max(0, new Date(to ?? Date.now()).getTime() - new Date(from).getTime());
    return formatMs(ms);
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
