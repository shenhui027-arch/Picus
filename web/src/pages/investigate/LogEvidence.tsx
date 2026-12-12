import { ExternalLink } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Tooltip, type Tone } from '../../ui';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import type { Step } from '../assistant/types';
import { formatWindow } from './format';

interface Window { start?: string; end?: string }

interface Template {
  id?: string;
  change?: string;
  level?: string;
  service?: string;
  count?: number;
  baseline_count?: number;
  estimated?: boolean;
  baseline_estimated?: boolean;
  template?: string;
  sample?: string;
  logql?: string;
}

interface Unmerged {
  service?: string;
  level?: string;
  lines?: number;
  baseline_lines?: number;
  sample?: string;
  logql?: string;
}

interface OverviewData {
  fault_window?: Window;
  baseline_windows?: Window[];
  templates?: Template[];
  unmerged?: Unmerged[];
  scan?: { warn_plus?: string; other_levels?: string };
  blind_spots?: string[];
}

interface SamplesData {
  id?: string;
  template?: string;
  logql?: string;
  window?: Window;
}

/** The JSON a log tool handed the model: after the header line, before any "not fully given" note. Null when it does not parse. */
/**
 * The data of a tool step: its whole result when the model was given only the tool's conclusion
 * (`concluded`), else what the model was given.
 */
export function parseStep<T>(step: Pick<Step, 'result' | 'concluded' | 'full_result'>): T | null {
  if (step.concluded && step.full_result) {
    try {
      const value: unknown = JSON.parse(step.full_result);
      return value && typeof value === 'object' ? (value as T) : null;
    } catch {
      return null;
    }
  }
  return step.result ? parseResult<T>(step.result) : null;
}

function parseResult<T>(result: string): T | null {
  const newline = result.indexOf('\n');
  if (newline < 0) return null;
  let body = result.slice(newline + 1);
  const cut = body.indexOf('\n\n[结果未给全]');
  if (cut >= 0) body = body.slice(0, cut);
  try {
    const value: unknown = JSON.parse(body);
    return value && typeof value === 'object' ? (value as T) : null;
  } catch {
    return null;
  }
}

/** The logs page's own URL shape (`q`, and `from`/`to` in unix seconds), opened in a new tab so the report stays put. */
function logsHref(logql: string | undefined, window: Window | undefined): string | null {
  if (!logql || logql.includes('[REDACTED]')) return null;
  const params = new URLSearchParams({ q: logql });
  const start = window?.start ? Date.parse(window.start) : NaN;
  const end = window?.end ? Date.parse(window.end) : NaN;
  if (!Number.isFinite(start) || !Number.isFinite(end) || start >= end) return null;
  params.set('from', String(Math.floor(start / 1000)));
  params.set('to', String(Math.ceil(end / 1000)));
  return `/logs?${params.toString()}`;
}

function OpenLink({ href }: { href: string | null }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'logEvidence' });
  if (!href) return null;
  return (
    <Tooltip content={t('open')}>
      <a href={href} target="_blank" rel="noreferrer" aria-label={t('open')} className="motion-fast inline-flex size-6 shrink-0 items-center justify-center rounded text-dim transition-colors hover:bg-panel-2 hover:text-accent-fg">
        <ExternalLink size={14} aria-hidden />
      </a>
    </Tooltip>
  );
}

const changeTone: Record<string, Tone> = { new: 'bad', surge: 'warn', gone: 'info', steady: 'neutral', unseen: 'warn', unread: 'warn' };

function Row({ id, change, level, service, lines, baseline, estimated, baselineEstimated, text, href }: {
  id?: string; change?: string; level?: string; service?: string; lines?: number; baseline?: number; estimated?: boolean; baselineEstimated?: boolean; text?: string; href: string | null;
}) {
  const { t } = useTranslation('investigate', { keyPrefix: 'logEvidence' });
  return (
    <li className="flex min-w-0 flex-wrap items-start gap-x-2 gap-y-0.5 text-xs leading-[22px]">
      {id && <span className="shrink-0 font-mono text-dim">{id}</span>}
      {change && <Badge tone={changeTone[change] ?? 'neutral'}>{t(`change.${change}`, { defaultValue: change })}</Badge>}
      {level && <span className="shrink-0 text-muted">{level}</span>}
      {service && <span className="min-w-0 break-all font-mono text-muted">{service}</span>}
      {lines !== undefined && (
        <span className="shrink-0 tabular-nums text-muted">
          {t('lines', {
            count: lines,
            lines: formatNumber(lines),
            mark: estimated ? '≈' : '',
            baseline: baseline === undefined ? '—' : `${baselineEstimated ? '≈' : ''}${formatNumber(baseline)}`,
          })}
        </span>
      )}
      <span className="min-w-0 flex-[1_1_180px] break-all font-mono text-code-fg">{text}</span>
      <OpenLink href={href} />
    </li>
  );
}

function Overview({ data }: { data: OverviewData }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'logEvidence' });
  const timezone = useTimezone();
  const fault = data.fault_window;
  const span = fault ? formatWindow(fault.start ?? null, fault.end ?? null, timezone) : null;
  const templates = data.templates ?? [];
  const unmerged = data.unmerged ?? [];
  const blind = data.blind_spots ?? [];
  const scan = data.scan;
  return (
    <div className="flex flex-col gap-1.5">
      <p className="m-0 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
        {span && <span>{t('faultWindow')} <span className="font-mono text-code-fg">{span}</span></span>}
        <span>{t('baselines', { count: data.baseline_windows?.length ?? 0 })}</span>
        {scan?.warn_plus && <Badge tone={scan.warn_plus === 'complete' ? 'ok' : 'warn'}>{t(`warnPlus.${scan.warn_plus}`, { defaultValue: scan.warn_plus })}</Badge>}
        {scan?.other_levels && <Badge tone={scan.other_levels === 'sampled_estimate' ? 'warn' : 'ok'}>{t(`otherLevels.${scan.other_levels}`, { defaultValue: scan.other_levels })}</Badge>}
      </p>
      {(templates.length > 0 || unmerged.length > 0) && (
        <ul className="m-0 flex list-none flex-col gap-1 p-0">
          {templates.map((item, index) => (
            <Row
              key={item.id ?? index} id={item.id} change={item.change} level={item.level} service={item.service} lines={item.count}
              baseline={item.baseline_count} estimated={item.estimated} baselineEstimated={item.baseline_estimated} text={item.template ?? item.sample} href={logsHref(item.logql, fault)}
            />
          ))}
          {unmerged.map((item, index) => (
            <Row key={`u${index}`} level={item.level} service={item.service} lines={item.lines} baseline={item.baseline_lines} text={item.sample} href={logsHref(item.logql, fault)} />
          ))}
        </ul>
      )}
      {blind.length > 0 && (
        <ul className="m-0 flex list-disc flex-col gap-0.5 pl-5 text-xs text-dim">
          {blind.map((text, index) => <li key={index}>{text}</li>)}
        </ul>
      )}
    </div>
  );
}

/** For the two log tools, a compact view of the templates they found with a link back to the logs page that reproduces each one. */
export function LogEvidence({ step }: { step: Step }) {
  const isOverview = step.name === 'log_overview';
  const isSamples = step.name === 'log_samples';
  const data = useMemo(
    () => (step.status === 'ok' && (isOverview || isSamples) ? parseStep<OverviewData & SamplesData>(step) : null),
    [step, isOverview, isSamples],
  );
  if (!data) return null;
  if (isOverview) return <Overview data={data} />;
  return (
    <ul className="m-0 flex list-none flex-col gap-1 p-0">
      <Row id={data.id} text={data.template} href={logsHref(data.logql, data.window)} />
    </ul>
  );
}
