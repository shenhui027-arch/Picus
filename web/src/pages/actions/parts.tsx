import { Bot, FileUp, Layers, Siren, User, UserX, Workflow } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useMe } from '../../lib/session';
import { Badge, Tooltip, type Tone } from '../../ui';
import type { ActionRequest, RequestStatus, Risk, Source, Step } from './api';
import { formatChangeSourceParts } from './changeApproval';

/** Operators and admins may file and decide requests; viewers only read. */
export function useCanOperate(): boolean {
  const role = useMe().data?.role;
  return role === 'admin' || role === 'operator';
}

const statusTones: Record<RequestStatus, Tone> = {
  pending: 'warn',
  approved: 'info',
  running: 'info',
  succeeded: 'ok',
  failed: 'bad',
  unknown: 'warn',
  rejected: 'neutral',
  expired: 'neutral',
  cancelled: 'neutral',
};

/** A terminal request has no steps to run: the session itself is what happens, so its states read as the session's. */
export const isTerminal = (request: Pick<ActionRequest, 'action'>): boolean => request.action === 'terminal.open';

/** An external MCP tool call: no device and no steps; the service, the tool and its arguments are what is being approved. */
export const isMcp = (request: Pick<ActionRequest, 'action'>): boolean => request.action === 'mcp.call';

export const isChangeRun = (request: Pick<ActionRequest, 'source'>): boolean => request.source === 'change_run';
export const isChangeGroup = (request: Pick<ActionRequest, 'action'>): boolean => request.action === 'change.group';
export const isManagedAction = (action: string): boolean => action.startsWith('managed.');

const windowEndCodes = ['user_revoked', 'terminated', 'ended_by_user', 'device_removed', 'scope_changed'];

/** A terminal request whose window was cut short: cancelled with the reason in its error code. */
export const endedEarly = (request: Pick<ActionRequest, 'action' | 'status' | 'error_code'>): boolean =>
  isTerminal(request) && request.status === 'cancelled' && windowEndCodes.includes(request.error_code);

export function StatusBadge({ status, action, errorCode }: { status: RequestStatus; action?: string; errorCode?: string }) {
  const { t } = useTranslation('actions');
  const label = t(`status.${status}`);
  if (action === 'terminal.open' && status === 'cancelled' && errorCode && windowEndCodes.includes(errorCode)) return <Badge tone="neutral">{t('statusTerminal.endedEarly')}</Badge>;
  return <Badge tone={statusTones[status]}>{action === 'terminal.open' ? t(`statusTerminal.${status}`, { defaultValue: label }) : label}</Badge>;
}

const riskTones: Record<Risk, Tone> = { low: 'neutral', medium: 'warn', high: 'bad' };

/** The risk of a request as shown: a shell that can run anything is always high. */
export const riskOf = (request: Pick<ActionRequest, 'action' | 'risk'>): Risk => (isTerminal(request) || isMcp(request) ? 'high' : request.risk);

export function RiskBadge({ risk }: { risk: Risk }) {
  const { t } = useTranslation('actions');
  return <Badge tone={riskTones[risk]}>{t(`risk.${risk}`)}</Badge>;
}

const sourceIcons: Record<Source, typeof User> = {
  manual: User,
  incident: Siren,
  ai: Bot,
  workflow: Workflow,
  change_run: Layers,
  managed: FileUp,
};

/** Who asked: a person by hand, an incident, a workflow run, a change run, or the AI (a candidate a person still has to confirm). */
export function SourceTag({ request }: { request: Pick<ActionRequest, 'source' | 'requested_by' | 'change'> }) {
  const { t } = useTranslation('actions');
  const { source } = request;
  const Icon = sourceIcons[source] ?? User;
  const behalf = onBehalfOf(request);
  const changeParts = source === 'change_run' ? formatChangeSourceParts(request.change) : null;
  return (
    <span className={`inline-flex items-center gap-1 whitespace-nowrap text-xs ${source === 'ai' ? 'text-accent-text' : 'text-dim'}`}>
      <Icon size={12} aria-hidden className="shrink-0" />
      {t(`source.${source}`)}
      {changeParts?.runId && <span>· #{changeParts.runId}</span>}
      {changeParts?.role && <span>· {changeParts.role}</span>}
      {changeParts?.seq && <span>· {t('change.step', { seq: changeParts.seq })}</span>}
      {behalf && <span className="text-dim">· {t('source.onBehalf', { name: behalf })}</span>}
    </span>
  );
}

/** Who filed the request, as shown: the AI has no stored name and is called the AI assistant in the user's language. */
export function useRequester(): (request: Pick<ActionRequest, 'source' | 'requested_by' | 'requested_by_name'>) => string {
  const { t } = useTranslation('actions');
  return request => {
    if (request.source === 'ai') return t('source.assistant');
    // A run nobody started by hand files under the workflow's own name.
    if (request.source === 'workflow' && !request.requested_by_name && request.requested_by === 'workflow') return t('source.workflow');
    return request.requested_by_name || request.requested_by;
  };
}

/** The person an AI request was raised for (the AI files it under its own name); '' when there is none. */
export function onBehalfOf(request: Pick<ActionRequest, 'source' | 'requested_by'>): string {
  return request.source === 'ai' && request.requested_by && request.requested_by !== 'ai' ? request.requested_by : '';
}

/** The translated name of an action; an id the catalog text does not know yet shows as itself. */
export function useActionName(): (id: string) => string {
  const { t } = useTranslation('actions');
  return id => t(`catalog.${id}.name`, { defaultValue: id });
}

/** One argv as a person would type it: arguments with spaces or shell characters are single-quoted. */
function commandLine(argv: string[]): string {
  return argv.map(arg => (arg === '' || /[\s'"\\$`*?;&|<>(){}[\]#~!]/.test(arg) ? `'${arg.replaceAll("'", `'\\''`)}'` : arg)).join(' ');
}

/** The parameter values in a short line that reads on its own: "nginx.service", "/var/log/app · 30 天前". */
export function useParamSummary(): (params: Record<string, string> | null | undefined) => string {
  const { t } = useTranslation('actions', { keyPrefix: 'params' });
  return params => Object.entries(params ?? {})
    .map(([name, value]) => t(`${name}.short`, { value, count: Number(value), defaultValue: value }))
    .join(' · ');
}

/**
 * A built-in step in one exact sentence. Its args are the behavior the Edge will apply (recursion, links, file
 * systems, what is removed), so each clause follows the arg rather than being assumed.
 */
function useBuiltinText(): (step: Step) => string {
  const { t } = useTranslation('actions', { keyPrefix: 'builtin' });
  return ({ builtin = '', args = {} }) => {
    switch (builtin) {
      case 'files.cleanup':
        return [
          t('cleanup.base', { dir: args.dir, count: Number(args.older_than_days) }),
          t(args.recursive === 'true' ? 'cleanup.recursive' : 'cleanup.topOnly'),
          t(args.follow_links === 'true' ? 'cleanup.followLinks' : 'cleanup.noFollowLinks'),
          t(args.cross_filesystems === 'true' ? 'cleanup.crossFs' : 'cleanup.noCrossFs'),
          ...(args.removes === 'files' ? [t('cleanup.filesOnly')] : []),
        ].join(t('cleanup.join'));
      case 'service.wait_active':
        return t('waitActive', { unit: args.unit, count: Number(args.timeout_seconds) });
      case 'diag.processes':
        return t('processes');
      case 'package.switch':
        return `${args.package ?? ''} (${args.from_version ?? ''} → ${args.to_version ?? ''})`.trim();
      case 'config.backup':
        return `config.backup ${args.root ?? ''}`.trim();
      case 'config.apply':
        return `config.apply ${args.root ?? ''}/${args.file ?? ''}`.trim();
      case 'config.restore':
        return `config.restore ${args.root ?? ''} (${args.backup_id ?? ''})`.trim();
      default:
        return [builtin, ...Object.entries(args).map(([key, value]) => `${key}=${value}`)].join(' ');
    }
  };
}

/** What an action will do, step by step: programs as command lines, built-in operations as sentences. */
export function StepsBlock({ steps, className = '' }: { steps: Step[]; className?: string }) {
  const builtinText = useBuiltinText();
  return (
    <ol className={`m-0 flex list-none flex-col gap-1 overflow-x-auto rounded-lg border border-line bg-code-bg px-3.5 py-3 text-xs leading-5 text-code-fg ${className}`}>
      {steps.map((step, index) => (
        <li key={index} className="flex min-w-0 gap-2">
          {step.exec ? (
            <span className="whitespace-pre font-mono"><span aria-hidden className="select-none text-dim">$ </span>{commandLine(step.exec)}</span>
          ) : (
            <>
              <span aria-hidden className="select-none font-mono text-accent-fg">›</span>
              <span className="min-w-0 break-words">{builtinText(step)}</span>
            </>
          )}
        </li>
      ))}
    </ol>
  );
}

/** A small heading over a drawer section. */
export function SectionTitle({ children, aside }: { children: ReactNode; aside?: ReactNode }) {
  return (
    <div className="mb-1.5 flex items-center gap-2">
      <h3 className="m-0 flex-1 text-xs font-semibold text-muted">{children}</h3>
      {aside}
    </div>
  );
}

/** A pending request nobody but its requester could decide: it does not move until someone can. */
export function NoApproverTag() {
  const { t } = useTranslation('actions', { keyPrefix: 'drawer' });
  return (
    <Tooltip content={t('noApproverTitle')}>
      <span tabIndex={0} className="ml-1.5 inline-flex items-center gap-1 rounded border border-warn/40 bg-warn-soft px-1.5 align-middle text-xs leading-5 text-fg">
        <UserX size={12} aria-hidden className="text-warn" />{t('noApproverTag')}
      </span>
    </Tooltip>
  );
}
