import { Bot, Siren, User } from 'lucide-react';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useMe } from '../../lib/session';
import { Badge, type Tone } from '../../ui';
import type { ActionRequest, RequestStatus, Risk, Source } from './api';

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
  rejected: 'neutral',
  expired: 'neutral',
  cancelled: 'neutral',
};

export function StatusBadge({ status }: { status: RequestStatus }) {
  const { t } = useTranslation('actions');
  return <Badge tone={statusTones[status]}>{t(`status.${status}`)}</Badge>;
}

const riskTones: Record<Risk, Tone> = { low: 'neutral', medium: 'warn', high: 'bad' };

export function RiskBadge({ risk }: { risk: Risk }) {
  const { t } = useTranslation('actions');
  return <Badge tone={riskTones[risk]}>{t(`risk.${risk}`)}</Badge>;
}

const sourceIcons: Record<Source, typeof User> = { manual: User, incident: Siren, ai: Bot };

/** Who asked: a person by hand, an incident, or the AI (a candidate a person still has to confirm). */
export function SourceTag({ request }: { request: Pick<ActionRequest, 'source' | 'requested_by'> }) {
  const { t } = useTranslation('actions');
  const { source } = request;
  const Icon = sourceIcons[source];
  const behalf = onBehalfOf(request);
  return (
    <span className={`inline-flex items-center gap-1 whitespace-nowrap text-xs ${source === 'ai' ? 'text-accent-text' : 'text-dim'}`}>
      <Icon size={12} aria-hidden className="shrink-0" />
      {t(`source.${source}`)}
      {behalf && <span className="text-dim">· {t('source.onBehalf', { name: behalf })}</span>}
    </span>
  );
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
export function commandLine(argv: string[]): string {
  return argv.map(arg => (arg === '' || /[\s'"\\$`*?;&|<>(){}[\]#~!]/.test(arg) ? `'${arg.replaceAll("'", `'\\''`)}'` : arg)).join(' ');
}

/** The parameter values in a short line that reads on its own: "nginx.service", "/var/log/app · 30 天前". */
export function useParamSummary(): (params: Record<string, string> | null | undefined) => string {
  const { t } = useTranslation('actions', { keyPrefix: 'params' });
  return params => Object.entries(params ?? {})
    .map(([name, value]) => t(`${name}.short`, { value, count: Number(value), defaultValue: value }))
    .join(' · ');
}

/** The commands, one per line, in the console's code style. */
export function CommandBlock({ commands, className = '' }: { commands: string[][]; className?: string }) {
  return (
    <pre className={`m-0 overflow-x-auto rounded-lg border border-line bg-code-bg px-3.5 py-3 font-mono text-xs leading-5 text-code-fg ${className}`}>
      {commands.map((argv, index) => (
        <div key={index} className="whitespace-pre"><span aria-hidden className="select-none text-dim">$ </span>{commandLine(argv)}</div>
      ))}
    </pre>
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
