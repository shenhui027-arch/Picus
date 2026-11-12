import { formatTime } from '../devices/format';
import type { Discovery, DiscoveryRun } from './api';
import { formatAge, noteText, runErrorText, sourceName } from './format';
import { t } from './text';

/** One run's outcome: when it finished and what it found, or why it failed; plus what the source noted. */
export function RunResult({ run, now, timezone }: { run: DiscoveryRun; now: string; timezone: string | undefined }) {
  const at = run.finished_at ?? run.started_at;
  const age = at ? formatAge(at, now) : '';
  const title = at ? formatTime(at, timezone) : undefined;
  const notes = run.notes ?? [];
  let outcome;
  if (!run.finished_at) outcome = <span className="text-muted" title={title}>{age ? t('discovery.runningSince', { age }) : t('discovery.running')}</span>;
  else if (run.error) {
    outcome = (
      <span>
        <span className="font-medium text-bad">{t('discovery.failed')}</span>
        <span className="text-muted" title={title}>{t('discovery.failedAt', { age })}</span>
        <span className="block break-words text-xs text-bad">{runErrorText(run.error)}</span>
      </span>
    );
  } else outcome = <span className="text-muted" title={title}>{t('discovery.ok', { age, nodes: run.nodes, edges: run.edges })}</span>;
  return (
    <span>
      {outcome}
      {notes.map((note, index) => <span key={index} className={`block break-words text-xs ${note.code === 'probe_summary' ? 'text-dim' : 'text-warn'}`}>{noteText(note)}</span>)}
    </span>
  );
}

/** Each automatic source with the last result of every scope it runs in (one Edge, one SNMP profile, ...). */
export function DiscoveryStatus({ discovery, timezone }: { discovery: Discovery; timezone: string | undefined }) {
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
