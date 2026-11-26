import type { ActionRequest, ChangeView } from './api';

export interface ParsedPrecheckArtifact {
  sha256?: string;
  file?: string;
  name?: string;
  version?: string;
}

export interface ParsedConfigEdit {
  file?: string;
  field: string;
  value: string;
}

export interface ParsedBaselineItem {
  path: string;
  sha256: string;
}

export interface ExtractedChangePrecheck {
  artifact: ParsedPrecheckArtifact | null;
  transaction: string[];
  scriptlets: string[] | null;
  baseline: ParsedBaselineItem[];
  configEdits: ParsedConfigEdit[];
}

/**
 * Change run approvals never allow self-approval, even if `can_decide` were set or a global
 * switch existed: when the signed-in username matches `requested_by`, approval is hidden.
 */
export function canApproveActionRequest(
  request: Pick<ActionRequest, 'source' | 'can_decide' | 'requested_by'>,
  currentUsername?: string,
): boolean {
  if (!request.can_decide) return false;
  if (request.source === 'change_run' && currentUsername && currentUsername === request.requested_by) {
    return false;
  }
  return true;
}

function asString(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

function asStringList(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : [];
}

function parseRecord(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  return raw as Record<string, unknown>;
}

function parseFieldsObject(raw: unknown, file?: string): ParsedConfigEdit[] {
  let obj = parseRecord(raw);
  if (!obj && typeof raw === 'string' && raw.trim()) {
    try {
      obj = parseRecord(JSON.parse(raw));
    } catch {
      obj = null;
    }
  }
  if (!obj) return [];
  return Object.entries(obj)
    .map(([field, value]) => ({
      ...(file ? { file } : {}),
      field,
      value: typeof value === 'string' ? value : String(value ?? ''),
    }))
    .sort((a, b) => a.field.localeCompare(b.field));
}

export function extractChangePrecheck(
  change: ChangeView | undefined,
  params: Record<string, string>,
): ExtractedChangePrecheck {
  const precheck = parseRecord(change?.precheck);
  const artifactObj = parseRecord(precheck?.artifact);

  const sha256 = asString(artifactObj?.sha256) || asString(precheck?.artifact_sha256) || asString(params.artifact);
  const file = asString(artifactObj?.file);
  const name = asString(artifactObj?.name) || asString(params.package);
  const version = asString(artifactObj?.version) || asString(params.to_version);

  const artifact: ParsedPrecheckArtifact | null =
    sha256 || file || (artifactObj && (name || version))
      ? {
          ...(sha256 ? { sha256 } : {}),
          ...(file ? { file } : {}),
          ...(name ? { name } : {}),
          ...(version ? { version } : {}),
        }
      : null;

  const transaction = asStringList(artifactObj?.transaction ?? precheck?.transaction);
  const rawScriptlets = artifactObj?.scriptlets ?? precheck?.scriptlets;
  const scriptlets = Array.isArray(rawScriptlets) ? asStringList(rawScriptlets) : null;

  const baselineMap = new Map<string, string>();
  const configObj = parseRecord(precheck?.config ?? precheck?.baseline);
  if (configObj) {
    for (const [path, digest] of Object.entries(configObj)) {
      if (typeof digest === 'string' && digest) baselineMap.set(path, digest);
    }
  }
  if (typeof precheck?.baseline === 'string' && precheck.baseline) {
    baselineMap.set(asString(params.file) || asString(params.root) || 'baseline', precheck.baseline);
  }
  if (params.baseline) {
    const key = params.file || params.root || 'baseline';
    if (!baselineMap.has(key)) baselineMap.set(key, params.baseline);
  }
  const baseline: ParsedBaselineItem[] = [...baselineMap.entries()]
    .map(([path, sha]) => ({ path, sha256: sha }))
    .sort((a, b) => a.path.localeCompare(b.path));

  const editsFromPrecheck = parseFieldsObject(
    precheck?.config_edits ?? precheck?.fields,
    asString(precheck?.file) || params.file,
  );
  const editsFromParams = parseFieldsObject(params.fields, params.file);
  const configEdits = editsFromPrecheck.length > 0 ? editsFromPrecheck : editsFromParams;

  return {
    artifact,
    transaction,
    scriptlets,
    baseline,
    configEdits,
  };
}

export function formatChangeSourceParts(change?: ChangeView): {
  runId?: number;
  role?: string;
  seq?: number;
} {
  if (!change) return {};
  return {
    ...(change.run_id > 0 ? { runId: change.run_id } : {}),
    ...(change.role ? { role: change.role } : {}),
    ...(change.seq ? { seq: change.seq } : {}),
  };
}
