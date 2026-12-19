import { useTranslation } from 'react-i18next';
import { StatusDot, Tooltip } from '../../ui';
import type { Discovery, DiscoveryRun } from './api';
import { formatAge, noteText, runErrorText, siteTime, sourceName } from './format';
import { runOverdue } from './marks';

/** Notes that only report what happened; the rest point at something to fix. */
const quietNotes = new Set(['probe_summary', 'walk_skipped']);

/** A scope that has missed a round: a small amber tag, the interval on hover. */
function Overdue({ intervalSeconds }: { intervalSeconds: number }) {
  const { t } = useTranslation('topology');
  return (
    <Tooltip content={t('discovery.overdueHint', { minutes: Math.max(1, Math.round(intervalSeconds / 60)) })}>
      <span className="topo-fade-in inline-flex h-[18px] shrink-0 items-center rounded border border-warn/40 bg-warn-soft px-1.5 text-[11px] font-medium leading-none text-warn">
        {t('discovery.overdue')}
      </span>
    </Tooltip>
  );
}

/** One run's outcome: when it finished and what it found, or why it failed; plus what the source noted. */
export function RunResult({ run, now, timezone }: { run: DiscoveryRun; now: string; timezone: string | undefined }) {
  const { t } = useTranslation('topology');
  const at = run.finished_at ?? run.started_at;
  const age = at ? formatAge(at, now) : '';
  const title = at ? siteTime(at, timezone) : undefined;
  const notes = run.notes ?? [];
  let outcome;
  // A scope deferred before it ever finished has nothing to show but the retry note.
  if (!run.finished_at && notes.some(note => note.code === 'retry_later')) outcome = null;
  else if (!run.finished_at) outcome = <Tooltip content={title ?? ''} disabled={!title}><span className="text-muted">{age ? t('discovery.runningSince', { age }) : t('discovery.running')}</span></Tooltip>;
  else if (run.error) {
    outcome = (
      <span>
        <Tooltip content={title ?? ''} disabled={!title}><span className="font-medium text-bad">{t('discovery.failed', { age })}</span></Tooltip>
        <span className="block break-words text-xs text-bad">{runErrorText(run.error)}</span>
      </span>
    );
  } else outcome = <Tooltip content={title ?? ''} disabled={!title}><span className="text-muted">{t('discovery.ok', { age, nodes: run.nodes, edges: run.edges })}</span></Tooltip>;
  return (
    <span>
      {outcome}
      {notes.map((note, index) => <span key={index} className={`block break-words text-xs ${quietNotes.has(note.code) ? 'text-dim' : 'text-warn'}`}>{noteText(note)}</span>)}
    </span>
  );
}

/** Each automatic source with the last result of every scope it runs in (one Edge, one SNMP profile, ...). */
export function DiscoveryStatus({ discovery, timezone }: { discovery: Discovery; timezone: string | undefined }) {
  const { t } = useTranslation('topology');
  const sources = discovery.sources ?? [];
  if (sources.length === 0) return <p className="text-[13px] text-muted">{t('discovery.none')}</p>;
  return (
    <ul className="grid grid-cols-1 gap-x-6 gap-y-3 text-[13px] leading-5 sm:grid-cols-2 lg:grid-cols-3">
      {sources.map(source => {
        const runs = source.runs ?? [];
        return (
          <li key={source.source} className="flex flex-col gap-0.5">
            <span className="font-medium">{sourceName(source.source)}</span>
            {runs.length === 0 && <span className="text-dim">{t('discovery.neverRun')}</span>}
            {runs.map(run => (
              <span key={run.scope} className="flex flex-wrap items-start gap-x-2">
                {run.label && <span className="font-mono text-xs leading-5 text-fg">{run.label}</span>}
                <RunResult run={run} now={discovery.now} timezone={timezone} />
                {runOverdue(run, source.interval_seconds, discovery.now) && <span className="flex h-5 items-center"><Overdue intervalSeconds={source.interval_seconds} /></span>}
              </span>
            ))}
          </li>
        );
      })}
    </ul>
  );
}

/** The side panel's short version: one line per source, with the failures spelled out under it. */
export function DiscoverySummary({ discovery, timezone }: { discovery: Discovery; timezone: string | undefined }) {
  const { t } = useTranslation('topology');
  return (
    <ul className="flex flex-col gap-1.5 text-[13px] leading-5">
      {(discovery.sources ?? []).map(source => {
        const runs = source.runs ?? [];
        const failed = runs.filter(run => run.error);
        const latest = runs.reduce<string | null>((at, run) => (run.finished_at && (!at || run.finished_at > at) ? run.finished_at : at), null);
        const overdue = runs.some(run => runOverdue(run, source.interval_seconds, discovery.now));
        const dotTone = runs.length === 0 ? 'neutral' : failed.length > 0 ? 'bad' : overdue ? 'warn' : 'ok';
        const latestTime = latest ? siteTime(latest, timezone) : '';
        return (
          <li key={source.source}>
            <span className="flex items-center gap-2">
              <StatusDot tone={dotTone} size="xs" />
              <span className="min-w-0 flex-1 truncate">{sourceName(source.source)}</span>
              {overdue && <Overdue intervalSeconds={source.interval_seconds} />}
              <Tooltip content={latestTime} disabled={!latestTime}>
                <span className={`shrink-0 text-xs ${failed.length > 0 ? 'text-bad' : 'text-dim'}`}>
                  {runs.length === 0 ? t('discovery.neverRun') : failed.length > 0 ? t('discovery.failedCount', { count: failed.length }) : latest ? formatAge(latest, discovery.now) : discovery.running ? t('discovery.running') : t('discovery.retryLater')}
                </span>
              </Tooltip>
            </span>
            {failed.map(run => (
              <span key={run.scope} className="block break-words pl-3.5 text-xs text-bad-text">
                {run.label ? `${run.label}${t('list.colon')}` : ''}{run.error && runErrorText(run.error)}
              </span>
            ))}
          </li>
        );
      })}
    </ul>
  );
}
