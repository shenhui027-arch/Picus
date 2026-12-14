import { ArrowRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import type { ApmCoverage } from '../telemetry/apmApi';

export function DownstreamSamples({ data }: { data: ApmCoverage }) {
  const { t } = useTranslation(['incidents', 'telemetry']);
  const paths = data.paths ?? [];
  if (!paths.length) {
    return <p className="text-muted">{t('group.trace.insufficient')}</p>;
  }
  return (
    <details>
      <summary className="cursor-pointer text-accent-fg">{t('group.trace.downstream')}</summary>
      <p className="my-1 text-muted">{t('group.trace.pathCaution')}</p>
      {data.paths_incomplete && <p className="my-1 text-warn">{t('group.trace.pathLimited')}</p>}
      <ul className="m-0 list-none divide-y divide-line p-0">
        {paths.map(({ trace_id, inferred, hops }, index) => (
          <li key={`${trace_id}-${index}`} className="space-y-1 py-2">
            <ol className="m-0 flex list-none flex-wrap gap-x-2 gap-y-1 p-0">
              {hops.map((hop, i) => {
                const hint = inferred && i === hops.length - 1;
                return (
                  <li key={i} className="flex min-w-0 max-w-full items-baseline gap-2">
                    {i > 0 && <ArrowRight size={13} aria-hidden className="shrink-0 self-start mt-0.5 text-muted" />}
                    <div className="min-w-0 [overflow-wrap:anywhere]">
                      <bdi className="font-medium text-fg">{hop.service}</bdi>
                      {hop.failed && <span className="ms-1 text-warn">{t('group.trace.failedSpan')}</span>}
                      {!hint && (
                        <div className="text-muted">
                          {t('telemetry:scope.dimensions.environment')} <bdi>{hop.environment || '—'}</bdi>
                          {' · '}{t('telemetry:scope.dimensions.namespace')} <bdi>{hop.namespace || '—'}</bdi>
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
