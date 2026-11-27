import type {
  CandidateStep,
  ChangeSkillDraft,
  ConfigFormat,
  DenoiseResult,
  EvidenceRef,
  Finding,
  ParamKind,
  Plan,
  PlanPhase,
  PlanStep,
} from './api';

export const planPhases: PlanPhase[] = ['precheck', 'version_check', 'change', 'verify'];
export const paramKinds: ParamKind[] = ['unit', 'package', 'version', 'path_key', 'int', 'enum'];
export const catalogComponents = ['nginx', 'redis', 'kafka'] as const;

const canonicalPackageOrder = ['SKILL.md', 'change.yaml', 'params.yaml', 'references/provenance.json'];

export function normalizeEvidence(evidence: DenoiseResult | null | undefined): DenoiseResult {
  return {
    steps: Array.isArray(evidence?.steps) ? evidence.steps : [],
    folded: Array.isArray(evidence?.folded) ? evidence.folded : [],
    side: Array.isArray(evidence?.side) ? evidence.side : [],
    gaps: Array.isArray(evidence?.gaps) ? evidence.gaps : [],
  };
}

export function normalizePlan(plan: Plan | null | undefined): Plan {
  return {
    name: plan?.name ?? '',
    title: plan?.title ?? '',
    description: plan?.description ?? '',
    component: plan?.component ?? '',
    kind: plan?.kind === 'config_change' ? 'config_change' : 'upgrade',
    summary: plan?.summary ?? '',
    risks: Array.isArray(plan?.risks) ? plan.risks : [],
    manual: Array.isArray(plan?.manual) ? plan.manual : [],
    roles: Array.isArray(plan?.roles) ? plan.roles : [],
    params: Array.isArray(plan?.params) ? plan.params : [],
    version_pairs: Array.isArray(plan?.version_pairs) ? plan.version_pairs : [],
    steps: Array.isArray(plan?.steps) ? plan.steps : [],
    rollback: Array.isArray(plan?.rollback) ? plan.rollback : [],
    open_questions: Array.isArray(plan?.open_questions) ? plan.open_questions : [],
    ...(plan?.config_edits ? { config_edits: plan.config_edits } : {}),
  };
}

/** "key=value" lines of a config edit, as the editor shows them. */
export function configFieldsToText(fields: string | undefined): string {
  if (!fields) return '';
  try {
    const obj = JSON.parse(fields) as Record<string, unknown>;
    return Object.entries(obj).map(([key, value]) => `${key}=${String(value)}`).join('\n');
  } catch {
    return '';
  }
}

/** The JSON object the API takes for "key=value" lines; blank lines are skipped. */
export function configTextToFields(text: string): string {
  const obj: Record<string, string> = {};
  for (const line of text.split('\n')) {
    const at = line.indexOf('=');
    if (at <= 0) continue;
    obj[line.slice(0, at).trim()] = line.slice(at + 1).trim();
  }
  return JSON.stringify(obj);
}

/** The usual configuration format of a component's main file. */
export function defaultConfigFormat(component: string): ConfigFormat {
  return component === 'redis' ? 'redis' : component === 'kafka' ? 'properties' : 'nginx';
}

export function normalizeFindings(findings: Finding[] | null | undefined): Finding[] {
  return Array.isArray(findings) ? findings : [];
}

export interface EvidenceLookupItem {
  group: 'step' | 'folded' | 'side' | 'gap';
  eventId: number;
  ref: EvidenceRef;
  command: string;
  gap: string;
  stepIndex?: number;
  retriedBy?: number;
}

/** Indexes every command or gap event across all four evidence groups by event_id. */
export function indexEvidence(evidence: DenoiseResult | null | undefined): Map<number, EvidenceLookupItem> {
  const norm = normalizeEvidence(evidence);
  const map = new Map<number, EvidenceLookupItem>();
  for (const step of norm.steps) {
    map.set(step.ref.event_id, {
      group: 'step',
      eventId: step.ref.event_id,
      ref: step.ref,
      command: step.command,
      gap: '',
      stepIndex: step.index,
    });
    for (const repeat of step.repeats ?? []) {
      map.set(repeat.event_id, {
        group: 'step',
        eventId: repeat.event_id,
        ref: repeat,
        command: step.command,
        gap: '',
        stepIndex: step.index,
      });
    }
  }
  for (const item of norm.folded) {
    map.set(item.ref.event_id, {
      group: 'folded',
      eventId: item.ref.event_id,
      ref: item.ref,
      command: item.command,
      gap: '',
    });
  }
  for (const item of norm.side) {
    map.set(item.ref.event_id, {
      group: 'side',
      eventId: item.ref.event_id,
      ref: item.ref,
      command: item.command,
      gap: '',
      retriedBy: item.retried_by,
    });
  }
  for (const item of norm.gaps) {
    map.set(item.ref.event_id, {
      group: 'gap',
      eventId: item.ref.event_id,
      ref: item.ref,
      command: '',
      gap: item.gap,
    });
  }
  return map;
}

/** Collects all event IDs referenced by any step in the plan. */
export function referencedEventIds(plan: Plan | null | undefined): Set<number> {
  const ids = new Set<number>();
  for (const step of plan?.steps ?? []) {
    for (const id of step.evidence ?? []) ids.add(id);
  }
  return ids;
}

/** True when neither a candidate step's primary event nor any of its folded repeats are cited by the plan. */
export function isStepEvidenceUnused(step: CandidateStep, referenced: Set<number>): boolean {
  if (referenced.has(step.ref.event_id)) return false;
  return !(step.repeats ?? []).some(r => referenced.has(r.event_id));
}

/** Returns every plan step citing `eventId` (including via a candidate step's repeats). */
export function stepsForEvent(
  plan: Plan | null | undefined,
  eventId: number,
  evidence: DenoiseResult | null | undefined,
): PlanStep[] {
  const idsToMatch = new Set<number>([eventId]);
  for (const candidate of evidence?.steps ?? []) {
    const allIds = [candidate.ref.event_id, ...(candidate.repeats ?? []).map(r => r.event_id)];
    if (allIds.includes(eventId)) {
      for (const id of allIds) idsToMatch.add(id);
    }
  }
  return (plan?.steps ?? []).filter(step => (step.evidence ?? []).some(id => idsToMatch.has(id)));
}

export type EvidenceSelection =
  | { kind: 'event'; eventId: number }
  | { kind: 'step'; stepId: string }
  | null;

export interface ThreeWayHighlight {
  eventIds: Set<number>;
  stepIds: Set<string>;
  primaryEventId: number | null;
  replayRef: EvidenceRef | null;
  recordCommand: string;
  recordGap: string;
}

/**
 * Resolves a selection in either the evidence panel or the plan panel into the three-way highlight:
 * linked evidence records, linked plan steps, and the replay timestamp reference.
 */
export function resolveThreeWayHighlight(
  selection: EvidenceSelection,
  plan: Plan | null | undefined,
  evidence: DenoiseResult | null | undefined,
): ThreeWayHighlight {
  const empty: ThreeWayHighlight = {
    eventIds: new Set(),
    stepIds: new Set(),
    primaryEventId: null,
    replayRef: null,
    recordCommand: '',
    recordGap: '',
  };
  if (!selection) return empty;
  const byEvent = indexEvidence(evidence);

  if (selection.kind === 'event') {
    const entry = byEvent.get(selection.eventId);
    const matchingSteps = stepsForEvent(plan, selection.eventId, evidence);
    return {
      eventIds: new Set([selection.eventId]),
      stepIds: new Set(matchingSteps.map(s => s.id)),
      primaryEventId: selection.eventId,
      replayRef: entry?.ref ?? null,
      recordCommand: entry?.command ?? '',
      recordGap: entry?.gap ?? '',
    };
  }

  const step = (plan?.steps ?? []).find(s => s.id === selection.stepId);
  if (!step) return empty;
  const eventIds = new Set<number>(step.evidence ?? []);
  let firstEntry: EvidenceLookupItem | undefined;
  for (const id of step.evidence ?? []) {
    const entry = byEvent.get(id);
    if (entry) {
      firstEntry = entry;
      break;
    }
  }
  return {
    eventIds,
    stepIds: new Set([step.id]),
    primaryEventId: firstEntry?.eventId ?? (step.evidence?.[0] ?? null),
    replayRef: firstEntry?.ref ?? null,
    recordCommand: firstEntry?.command ?? '',
    recordGap: firstEntry?.gap ?? '',
  };
}

export function groupStepsByPhase(steps: PlanStep[] | null | undefined): { phase: PlanPhase; steps: PlanStep[] }[] {
  const buckets = new Map<PlanPhase, PlanStep[]>(planPhases.map(phase => [phase, []]));
  for (const step of steps ?? []) {
    const phase = planPhases.includes(step.phase) ? step.phase : 'change';
    buckets.get(phase)!.push(step);
  }
  return planPhases
    .map(phase => ({ phase, steps: buckets.get(phase)! }))
    .filter(group => group.steps.length > 0);
}

export function partitionFindings(findings: Finding[] | null | undefined) {
  const list = normalizeFindings(findings);
  const errors: Finding[] = [];
  const warnings: Finding[] = [];
  const byStep = new Map<string, Finding[]>();
  const unregisteredSteps = new Set<string>();

  for (const item of list) {
    if (item.level === 'error') errors.push(item);
    else warnings.push(item);
    if (item.step) {
      const existing = byStep.get(item.step) ?? [];
      existing.push(item);
      byStep.set(item.step, existing);
      if (item.rule === 'action-unregistered') {
        unregisteredSteps.add(item.step);
      }
    }
  }
  return { errors, warnings, byStep, unregisteredSteps };
}

export function publishBlockReason(
  draft: Pick<ChangeSkillDraft, 'status' | 'can_publish' | 'can_edit'>,
  role?: string,
): 'selfPublish' | 'adminOnly' | null {
  if (draft.status !== 'draft' || draft.can_publish) return null;
  if (draft.can_edit) return 'selfPublish';
  if (role !== 'admin') return 'adminOnly';
  return 'selfPublish';
}

export function buildReplayUrl(
  ref: Pick<EvidenceRef, 'session_id' | 'offset_ms'>,
  sourceChangeId?: number | null,
): string {
  const sp = new URLSearchParams();
  sp.set('offset_ms', String(Math.max(0, Math.round(ref.offset_ms))));
  if (sourceChangeId && sourceChangeId > 0) {
    sp.set('change', String(sourceChangeId));
  }
  return `/terminal/sessions/${ref.session_id}?${sp.toString()}`;
}

export function sortPackageFiles(files: Record<string, string> | null | undefined): [string, string][] {
  if (!files) return [];
  const entries = Object.entries(files);
  return entries.sort(([a], [b]) => {
    const ia = canonicalPackageOrder.indexOf(a);
    const ib = canonicalPackageOrder.indexOf(b);
    if (ia >= 0 && ib >= 0) return ia - ib;
    if (ia >= 0) return -1;
    if (ib >= 0) return 1;
    return a.localeCompare(b);
  });
}

export function shortDigest(digest: string): string {
  if (!digest) return '—';
  if (digest.length <= 24) return digest;
  return `${digest.slice(0, 15)}…${digest.slice(-8)}`;
}

export function formatParamsText(params?: Record<string, string>): string {
  if (!params) return '';
  return Object.entries(params)
    .map(([key, value]) => `${key}=${value}`)
    .join('\n');
}

export function parseParamsText(text: string): Record<string, string> | undefined {
  const result: Record<string, string> = {};
  for (const rawLine of text.split('\n')) {
    const line = rawLine.trim();
    if (!line) continue;
    const eq = line.indexOf('=');
    if (eq <= 0) continue;
    const key = line.slice(0, eq).trim();
    const val = line.slice(eq + 1).trim();
    if (key) result[key] = val;
  }
  return Object.keys(result).length > 0 ? result : undefined;
}

export function parseCommaList(text: string): string[] {
  return text
    .split(',')
    .map(part => part.trim())
    .filter(Boolean);
}

export function parseEventIdList(text: string): number[] {
  return text
    .split(/[\s,]+/)
    .map(part => Number(part.trim()))
    .filter(num => Number.isInteger(num) && num > 0);
}

export function parseLines(text: string): string[] {
  return text
    .split('\n')
    .map(line => line.trim())
    .filter(Boolean);
}

/**
 * Groups the config.apply steps a reviewer fills in. The copies of one recorded edit made for each
 * role (canary, follower) share one set of fields: same captured command (evidence) and same
 * parameters. A step without evidence, or a copy whose stored edit differs from the group's, is
 * reviewed on its own, so opening and saving never overwrites an edit the reviewer did not see.
 */
export function configEditGroups(plan: Pick<Plan, 'steps' | 'config_edits'>): { ids: string[]; title: string }[] {
  const groups: { key: string; ids: string[]; title: string }[] = [];
  const editOf = (id: string) => JSON.stringify(plan.config_edits?.[id] ?? null);
  for (const step of plan.steps ?? []) {
    if (step.phase !== 'change' || step.action !== 'config.apply') continue;
    const evidence = step.evidence ?? [];
    const key = evidence.length > 0 ? JSON.stringify([evidence, Object.entries(step.params ?? {}).sort()]) : '';
    const group = key ? groups.find(g => g.key === key && editOf(g.ids[0]) === editOf(step.id)) : undefined;
    if (group) group.ids.push(step.id);
    else groups.push({ key, ids: [step.id], title: step.title });
  }
  return groups.map(({ ids, title }) => ({ ids, title }));
}
