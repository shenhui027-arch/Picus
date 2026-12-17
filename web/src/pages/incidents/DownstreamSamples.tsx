import { ArrowRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import type { ApmCoverage } from '../telemetry/apmApi';
import { formatDuration } from '../telemetry/common';

// One trace can show both outcomes on different branches. Count it at most once per outcome.
export function traceEvidence(paths: NonNullable<ApmCoverage['paths']>) {
  const compared = new Set<string>();
  const both = new Set<string>();
  const one = new Set<string>();
  for (const { trace_id, inferred, hops } of paths) {
    for (const hop of hops.slice(1, inferred ? -1 : undefined)) {
      if (!hop.error_pair) continue;
      compared.add(trace_id);
      if (hop.error_pair === 'both') both.add(trace_id);
      if (hop.error_pair === 'entry_only' || hop.error_pair === 'downstream_only') one.add(trace_id);
    }
  }
  return { compared: compared.size, both: both.size, one: one.size };
}

export function DownstreamSamples({ data }: { data: ApmCoverage }) {
  const { t } = useTranslation(['incidents', 'telemetry']);
  const paths = data.paths ?? [];
  if (!paths.length) {
    return <p className="text-muted">{t('group.trace.insufficient')}</p>;
  }
  const scopeMissing = paths.some(({ inferred, hops }) => hops.some((hop, i) =>
    !(inferred && i === hops.length - 1) && (!hop.namespace?.trim() || !hop.environment?.trim())));
  const partial = data.paths_incomplete || data.partial_traces > 0 || data.traces_unavailable > 0;
  const evidence = traceEvidence(paths);
  return (
    <details className="@container">
      <summary className="cursor-pointer text-accent-fg">{t('group.trace.downstream')}</summary>
      <p className="my-1 font-medium tabular-nums text-fg">
        {evidence.compared ? t('group.trace.compared', evidence) : t('group.trace.noComparison')}
      </p>
      <p className="my-1 text-muted">{t('group.trace.pathCaution')}</p>
      {partial && <p className="my-1 text-warn">{t('group.trace.pathLimited')}</p>}
      {scopeMissing && <p className="my-1 text-warn">{t('group.trace.scopeMissing')}</p>}
      <ul className="m-0 list-none divide-y divide-line p-0">
        {paths.map(({ trace_id, inferred, hops }, index) => (
          <li key={`${trace_id}-${index}`} className="space-y-1 py-2">
            <ol className="m-0 flex list-none flex-col gap-x-2 gap-y-1 p-0 @md:flex-row @md:flex-wrap">
              {hops.map((hop, i) => {
                const hint = inferred && i === hops.length - 1;
                return (
                  <li key={i} className="flex min-w-0 max-w-full items-baseline gap-2">
                    {i > 0 && <ArrowRight size={13} aria-hidden className="mt-0.5 shrink-0 rotate-90 self-start text-muted @md:rotate-0" />}
                    <div className="min-w-0 [overflow-wrap:anywhere] first:ms-[21px] @md:first:ms-0">
                      <bdi className="font-medium text-fg">{hop.service}</bdi>
                      {hop.failed && <span className="ms-1 text-warn">{t('group.trace.failedSpan')}</span>}
                      {i > 0 && !hint && (
                        <span className="ms-2 tabular-nums">
                          {hop.clock_conflict ? <span className="text-warn">{t('group.trace.clockConflict')}</span>
                            : hop.start_offset_ms == null ? t('group.trace.timeMissing')
                            : <span className="whitespace-nowrap">+{formatDuration(hop.start_offset_ms)}</span>}
                        </span>
                      )}
                      {!hint && (
                        <div className="text-muted">
                          {t('telemetry:scope.dimensions.environment')} <bdi>{hop.environment || '—'}</bdi>
                          {' · '}{t('telemetry:scope.dimensions.namespace')} <bdi>{hop.namespace || '—'}</bdi>
                        </div>
                      )}
                      {!hint && hop.shared_callers != null && hop.shared_callers > 1 && (
                        <div className="font-medium text-fg">{t('group.trace.sharedDependency', { count: hop.shared_callers })}</div>
                      )}
                      {i > 0 && !hint && (
                        <div className={hop.error_pair === 'both' ? 'text-warn' : hop.error_pair ? 'text-fg' : 'text-muted'}>
                          {t(`group.trace.pair.${hop.error_pair ?? 'unknown'}`)}
                        </div>
                      )}
                    </div>
                  </li>
                );
              })}
            </ol>
            <div className="flex flex-wrap items-baseline justify-between gap-x-2 text-muted">
              <span>{t(inferred ? 'group.trace.inferred' : 'group.trace.observed')}</span>
              <Link className="text-accent-fg hover:underline" title={trace_id}
                to={`/explore?tab=traces&trace=${encodeURIComponent(trace_id)}`}>
                {t('group.trace.openTrace', { id: trace_id.slice(-8) })}
              </Link>
            </div>
          </li>
        ))}
      </ul>
    </details>
  );
}
