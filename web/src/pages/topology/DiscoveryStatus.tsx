import { useTranslation } from 'react-i18next';
import type { Discovery, DiscoveryRun } from './api';
import { formatAge, noteText, runErrorText, siteTime, sourceName } from './format';

/** Notes that only report what happened; the rest point at something to fix. */
const quietNotes = new Set(['probe_summary', 'walk_skipped']);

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
  else if (!run.finished_at) outcome = <span className="text-muted" title={title}>{age ? t('discovery.runningSince', { age }) : t('discovery.running')}</span>;
  else if (run.error) {
    outcome = (
      <span>
        <span className="font-medium text-bad" title={title}>{t('discovery.failed', { age })}</span>
        <span className="block break-words text-xs text-bad">{runErrorText(run.error)}</span>
      </span>
    );
  } else outcome = <span className="text-muted" title={title}>{t('discovery.ok', { age, nodes: run.nodes, edges: run.edges })}</span>;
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
    <ul className="flex flex-col gap-2.5 text-[13px] leading-5">
      {sources.map(source => {
        const runs = source.runs ?? [];
        return (
          <li key={source.source} className="flex flex-col gap-0.5">
            <span className="font-medium">{sourceName(source.source)}</span>
            {runs.length === 0 && <span className="text-dim">{t('discovery.neverRun')}</span>}
            {runs.map(run => (
              <span key={run.scope} className="flex flex-wrap gap-x-2">
                {run.label && <span className="font-mono text-xs leading-5 text-fg">{run.label}</span>}
                <RunResult run={run} now={discovery.now} timezone={timezone} />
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
        const dot = runs.length === 0 ? 'bg-dim' : failed.length > 0 ? 'bg-bad' : 'bg-ok';
        return (
          <li key={source.source}>
            <span className="flex items-center gap-2">
              <span aria-hidden className={`h-1.5 w-1.5 shrink-0 rounded-full ${dot}`} />
              <span className="min-w-0 flex-1 truncate">{sourceName(source.source)}</span>
              <span className={`shrink-0 text-xs ${failed.length > 0 ? 'text-bad' : 'text-dim'}`} title={latest ? siteTime(latest, timezone) : undefined}>
                {runs.length === 0 ? t('discovery.neverRun') : failed.length > 0 ? t('discovery.failedCount', { count: failed.length }) : latest ? formatAge(latest, discovery.now) : discovery.running ? t('discovery.running') : t('discovery.retryLater')}
              </span>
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
