import type { TFunction } from 'i18next';
import { isObject, uiArgs } from '../../genui/format';
import { isShowUi } from '../../genui/ShownUi';
import { canonicalTemplateKey } from '../reports/templatePreview';
import type { PageTemplate } from '../reports/types';
import type { AssistantCustomTemplate, CustomTemplateScope, CustomTemplateTheme } from './api';
import type { Message } from './types';

export interface AssistantTemplateOption extends PageTemplate {
  source: 'custom' | 'builtin';
  scope?: CustomTemplateScope;
  theme?: CustomTemplateTheme;
  description?: string;
  baseTemplateKey?: string;
}

export function isCustomTemplate(tpl: PageTemplate | AssistantTemplateOption): tpl is AssistantTemplateOption & { source: 'custom' } {
  return ('source' in tpl && tpl.source === 'custom') || tpl.key.startsWith('custom:');
}

export function resolveTemplateTitle(
  tpl: PageTemplate | AssistantTemplateOption,
  tReports: TFunction<'reports'>,
): string {
  if (isCustomTemplate(tpl)) return tpl.title || tpl.key;
  return tReports(`templates.titles.${tpl.key}`, { defaultValue: tpl.title || tpl.key });
}

export function resolveTemplateSummary(
  tpl: PageTemplate | AssistantTemplateOption,
  tReports: TFunction<'reports'>,
): string {
  if (isCustomTemplate(tpl)) {
    const explicit = ('description' in tpl ? tpl.description : undefined) || tpl.purpose || '';
    if (explicit.trim()) return explicit.trim();
    const baseKey = 'baseTemplateKey' in tpl && tpl.baseTemplateKey ? canonicalTemplateKey(tpl.baseTemplateKey) : '';
    return baseKey ? tReports(`templates.summaries.${baseKey}`, { defaultValue: '' }) : '';
  }
  return tReports(`templates.summaries.${tpl.key}`, { defaultValue: tpl.purpose || '' });
}

/**
 * Normalizes a studio custom template (`custom:<id>`) into the unified `AssistantTemplateOption`
 * shape so Composer, Slash menu, and ConvertReportDialog render both built-in and custom layouts
 * with identical visual fidelity.
 */
export function adaptCustomTemplate(
  custom: AssistantCustomTemplate,
  builtins: readonly PageTemplate[],
): AssistantTemplateOption {
  const baseKey = custom.base_template_key || custom.template_key;
  const canonicalBase = baseKey ? canonicalTemplateKey(baseKey) : '';
  const base = builtins.find(tpl => tpl.key === baseKey || tpl.key === canonicalBase);
  const spec = custom.layout_spec;

  return {
    key: custom.key,
    version: custom.template_version || base?.version || 1,
    title: custom.name || custom.key,
    purpose: custom.description || base?.purpose,
    description: custom.description,
    entrypoints: ['assistant'],
    skills: base?.skills ?? [],
    slots: spec?.slots?.length ? spec.slots : (base?.slots ?? []),
    blocks: spec?.blocks?.length ? spec.blocks : (base?.blocks ?? []),
    cover: spec?.cover?.length ? spec.cover : (base?.cover ?? []),
    sections: spec?.sections?.length ? spec.sections : base?.sections,
    example: true,
    assistant_eligible: custom.assistant_eligible,
    category: custom.category || base?.category || 'analysis',
    source: 'custom',
    scope: custom.scope,
    theme: custom.theme,
    baseTemplateKey: baseKey,
  };
}

/**
 * Merges assistant-eligible custom templates (first) and built-in templates (second),
 * deduplicating by key and filtering out hidden/ineligible entries.
 */
export function mergeAssistantTemplates(
  builtins: readonly PageTemplate[],
  customs: readonly AssistantCustomTemplate[],
): AssistantTemplateOption[] {
  const seen = new Set<string>();
  const merged: AssistantTemplateOption[] = [];

  for (const ct of customs) {
    if (!ct.assistant_eligible || seen.has(ct.key)) continue;
    seen.add(ct.key);
    merged.push(adaptCustomTemplate(ct, builtins));
  }

  for (const tpl of builtins) {
    if (tpl.hidden || seen.has(tpl.key)) continue;
    seen.add(tpl.key);
    merged.push({ ...tpl, source: 'builtin' });
  }

  return merged;
}

export interface ConversationSignals {
  tools: Set<string>;
  components: Set<string>;
  contextKinds: Set<string>;
  hasFrozenFigures: boolean;
  textSample: string;
}

export function extractConversationSignals(
  messages: readonly Message[],
  targetMessage?: Message,
): ConversationSignals {
  const tools = new Set<string>();
  const components = new Set<string>();
  const contextKinds = new Set<string>();
  let hasFrozenFigures = false;
  const textParts: string[] = [];

  const relevant = targetMessage ? [targetMessage] : messages.filter(m => m.id > 0);
  for (const msg of relevant) {
    if (msg.context?.kind) contextKinds.add(msg.context.kind);
    if (msg.content) textParts.push(msg.content.slice(0, 300));
    for (const step of msg.steps ?? []) {
      if (step.kind === 'tool' && step.status === 'ok') {
        tools.add(step.name.toLowerCase());
        if (isShowUi(step)) {
          const args = uiArgs(step.arguments);
          for (const comp of args?.components ?? []) {
            if (!isObject(comp) || typeof comp.component !== 'string') continue;
            components.add(comp.component);
            if (comp.component === 'VisualCanvas' || comp.component === 'CompareCard' || comp.component === 'WhatIf') {
              hasFrozenFigures = true;
            }
          }
        }
      }
    }
  }

  // Include user context from the conversation if targetMessage alone had none.
  if (targetMessage && contextKinds.size === 0) {
    for (const msg of messages) {
      if (msg.context?.kind) contextKinds.add(msg.context.kind);
    }
  }

  return {
    tools,
    components,
    contextKinds,
    hasFrozenFigures,
    textSample: textParts.join(' ').toLowerCase(),
  };
}

export interface TemplateRecommendation {
  recommended: boolean;
  score: number;
}

/**
 * Lightweight deterministic domain-fit scoring between the conversation's evidence/GenUI figures
 * and each template's category, blocks, and key, so ConvertReportDialog can surface subtle
 * recommendation hints without guessing or mutating data.
 */
export function rankTemplatesForConversation(
  templates: readonly AssistantTemplateOption[],
  messages: readonly Message[],
  targetMessage?: Message,
): Map<string, TemplateRecommendation> {
  const signals = extractConversationSignals(messages, targetMessage);
  const hasTool = (re: RegExp) => [...signals.tools].some(name => re.test(name));
  const scores = new Map<string, number>();

  for (const tpl of templates) {
    const key = (tpl.baseTemplateKey || tpl.key).toLowerCase();
    const blockTypes = new Set((tpl.blocks ?? []).map(b => b.type));
    let score = 0;

    if (signals.contextKinds.has('incident') || hasTool(/incident|rca|alert/) || signals.components.has('IncidentCard')) {
      if (tpl.category === 'incident' || /incident|postmortem|rca/.test(key)) score += 4;
      if (blockTypes.has('timeline') || blockTypes.has('ranking')) score += 1;
    }

    if (signals.contextKinds.has('kube_workload') || hasTool(/kube|k8s|pod|container/) || /\boom\b|restart|pod/.test(signals.textSample)) {
      if (/pod-oom|oom|restart/.test(key)) score += 5;
    }

    if (signals.contextKinds.has('log_query') || hasTool(/log/) || /\blog|日志/.test(signals.textSample)) {
      if (/log/.test(key) || blockTypes.has('log_excerpt')) score += 4;
    }

    if (signals.components.has('CompareCard') || /发布前|发布后|release|before.*after/.test(signals.textSample)) {
      if (/post-release|before-after|compare/.test(key) || blockTypes.has('comparison')) score += 5;
    }

    if (signals.components.has('WhatIf') || /扩容|容量|waterline|capacity|forecast|副本/.test(signals.textSample)) {
      if (/capacity|forecast/.test(key) || blockTypes.has('stats')) score += 4;
    }

    if (signals.contextKinds.has('service') || hasTool(/metric|promql|trace|service|apm/) || signals.components.has('Topology')) {
      if (/service-health|latency|error-spike/.test(key)) score += 3;
      if (signals.components.has('Topology') && blockTypes.has('topology')) score += 3;
    }

    if (hasTool(/security|vuln|cve|audit/) || /安全|漏洞|cve/.test(signals.textSample)) {
      if (/security/.test(key)) score += 5;
    }

    if (signals.components.has('Chart') && blockTypes.has('chart')) {
      score += 1;
    }

    if (signals.hasFrozenFigures && key === 'general-analysis') {
      score += 3;
    }

    scores.set(tpl.key, score);
  }

  const ranked = [...scores.entries()]
    .filter(([, score]) => score >= 3)
    .sort((a, b) => b[1] - a[1]);
  const topScore = ranked[0]?.[1] ?? 0;
  const recommendedKeys = new Set(
    ranked
      .filter(([, score]) => score >= Math.max(3, topScore - 1))
      .slice(0, 2)
      .map(([key]) => key),
  );

  const result = new Map<string, TemplateRecommendation>();
  for (const tpl of templates) {
    result.set(tpl.key, {
      recommended: recommendedKeys.has(tpl.key),
      score: scores.get(tpl.key) ?? 0,
    });
  }
  return result;
}
