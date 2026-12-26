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

export function resolveInitialTemplate({
  initialTemplateKey,
  templateItems,
  builtinPending,
  customPending,
}: {
  initialTemplateKey?: string;
  templateItems: readonly PageTemplate[];
  builtinPending: boolean;
  customPending: boolean;
}): { status: 'wait' | 'consumed'; match?: PageTemplate } {
  if (!initialTemplateKey || templateItems.length === 0) return { status: 'wait' };
  if (initialTemplateKey.startsWith('custom:') && customPending) return { status: 'wait' };
  if (!initialTemplateKey.startsWith('custom:') && builtinPending) return { status: 'wait' };
  const match = templateItems.find(item => item.key === initialTemplateKey);
  return { status: 'consumed', match };
}

export interface ConversationSignals {
  tools: Set<string>;
  components: Set<string>;
  contextKinds: Set<string>;
  hasFrozenFigures: boolean;
  evidenceCount: number;
  figureCount: number;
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
  let evidenceCount = 0;
  let figureCount = 0;
  const textParts: string[] = [];

  const relevant = targetMessage ? [targetMessage] : messages.filter(m => m.id > 0);
  for (const msg of relevant) {
    if (msg.context?.kind) contextKinds.add(msg.context.kind);
    if (msg.content) textParts.push(msg.content.slice(0, 300));
    for (const step of msg.steps ?? []) {
      if (step.kind === 'tool' && step.status === 'ok') {
        const lower = step.name.toLowerCase();
        tools.add(lower);
        if (isShowUi(step)) {
          const args = uiArgs(step.arguments);
          for (const comp of args?.components ?? []) {
            if (!isObject(comp) || typeof comp.component !== 'string') continue;
            components.add(comp.component);
            figureCount += 1;
            if (comp.component === 'VisualCanvas' || comp.component === 'CompareCard' || comp.component === 'WhatIf') {
              hasFrozenFigures = true;
            }
          }
        } else {
          evidenceCount += 1;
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
    evidenceCount,
    figureCount,
    textSample: textParts.join(' ').toLowerCase(),
  };
}

export interface TemplateRecommendation {
  recommended: boolean;
  score: number;
  matchedSlots: number;
  totalSlots: number;
  matchedEvidence: number;
}

function slotMatchesSignals(
  slot: PageTemplate['slots'][number],
  signals: ConversationSignals,
): boolean {
  const sources = slot.sources ?? [];
  if (sources.length === 0) return signals.evidenceCount > 0 || signals.figureCount > 0;
  return sources.some(src => {
    const kind = src.kind.toLowerCase();
    if (kind === '*') return signals.evidenceCount > 0 || signals.figureCount > 0;
    if (kind === 'show_ui') return signals.figureCount > 0;
    if (kind === 'platform') return signals.contextKinds.size > 0 || signals.evidenceCount > 0;
    return signals.tools.has(kind);
  });
}

function countMatchedEvidenceForTemplate(
  tpl: AssistantTemplateOption,
  signals: ConversationSignals,
): number {
  const blockTypes = new Set((tpl.blocks ?? []).map(b => b.type));
  const key = (tpl.baseTemplateKey || tpl.key).toLowerCase();
  let matched = 0;

  if (signals.components.has('VisualCanvas') && (blockTypes.has('visual_canvas') || key === 'general-analysis')) {
    matched += 1;
  }
  if (signals.components.has('CompareCard') && (blockTypes.has('compare_card') || blockTypes.has('comparison') || /compare|release|before-after/.test(key))) {
    matched += 1;
  }
  if (signals.components.has('WhatIf') && (blockTypes.has('what_if') || blockTypes.has('stats') || /capacity|forecast/.test(key))) {
    matched += 1;
  }
  if (signals.components.has('Chart') && (blockTypes.has('chart') || blockTypes.has('sparkline'))) {
    matched += 1;
  }
  if (signals.components.has('Topology') && blockTypes.has('topology')) {
    matched += 1;
  }
  if (signals.components.has('Table') && (blockTypes.has('table') || blockTypes.has('evidence'))) {
    matched += 1;
  }

  for (const tool of signals.tools) {
    if (tool === 'show_ui') continue;
    if (/promql|metric/.test(tool) && (blockTypes.has('chart') || blockTypes.has('stats') || blockTypes.has('sparkline'))) {
      matched += 1;
    } else if (/log/.test(tool) && (blockTypes.has('log_excerpt') || blockTypes.has('evidence') || /log/.test(key))) {
      matched += 1;
    } else if (/trace/.test(tool) && (blockTypes.has('waterfall') || /trace|latency/.test(key))) {
      matched += 1;
    } else if (/topology/.test(tool) && blockTypes.has('topology')) {
      matched += 1;
    } else if (/restart|incident|rca|alert/.test(tool) && (blockTypes.has('timeline') || blockTypes.has('ranking') || tpl.category === 'incident')) {
      matched += 1;
    } else if (blockTypes.has('evidence') || key === 'general-analysis') {
      matched += 1;
    }
  }

  return matched;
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
    const slots = tpl.slots ?? [];
    const totalSlots = slots.length;
    const matchedSlots = totalSlots > 0
      ? slots.filter(slot => slotMatchesSignals(slot, signals)).length
      : 0;
    const matchedEvidence = countMatchedEvidenceForTemplate(tpl, signals);
    result.set(tpl.key, {
      recommended: recommendedKeys.has(tpl.key),
      score: scores.get(tpl.key) ?? 0,
      matchedSlots,
      totalSlots,
      matchedEvidence,
    });
  }
  return result;
}
