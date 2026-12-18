import { useQuery } from '@tanstack/react-query';
import { ChartLine, Sparkles } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { askAssistant, type PageSubject } from '../../lib/assistantDock';
import { Tooltip } from '../../ui';
import { useSkills } from '../skills/api';
import { formatUnit, type TimeRange } from '../telemetry/common';
import { exactly, metricsHref, withSelector } from '../telemetry/links';
import { rangeQuery, seriesName, type MetricPanel } from '../telemetry/metricsApi';
import { TimeSeriesChart } from '../telemetry/TimeSeriesChart';
import { catalogEntry, type CatalogMetric } from './catalog';

const section = 'flex flex-col gap-2 border-t border-line pt-4';
const heading = 'flex items-center gap-1 text-[13px] font-semibold leading-5';

export function MetricChart({ metric, title, query, range }: {
  metric: MetricPanel | CatalogMetric; title: string; query: string; range: TimeRange;
}) {
  const { t } = useTranslation('topology');
  const result = useQuery(rangeQuery(query, range));
  const series = useMemo(
    () => (result.data?.items ?? []).map(item => ({
      name: seriesName(metric.legend, item.labels), points: item.points,
      ...(result.data?.items.length === 1 ? { colorVar: '--color-accent-fg', fill: true } : {}),
    })),
    [result.data, metric.legend],
  );
  // A metric this exporter does not report draws nothing rather than an empty frame.
  if (!series.some(s => s.points.some(([, value]) => value !== null))) return null;
  // One series: its latest value beside the caption stands in for the legend.
  const latest = series.length === 1 ? [...series[0].points].reverse().find(([, value]) => value !== null)?.[1] : undefined;
  return (
    <div data-metric-chart className="page-enter min-w-0">
      <div className="flex items-baseline gap-2">
        <h4 className="min-w-0 flex-1 truncate text-[13px] font-medium">{title}</h4>
        {latest != null && <span className="shrink-0 text-[13px] font-semibold tabular-nums">{formatUnit(latest, metric.unit)}</span>}
        <Link to={metricsHref(query, undefined, { from: range.start, to: range.end })} aria-label={t('pack.openMetric', { metric: title })} className="motion-fast shrink-0 self-center rounded p-0.5 text-dim transition-colors hover:text-fg">
          <ChartLine size={13} aria-hidden />
        </Link>
      </div>
      <div className="-mx-2 mt-1">
        <TimeSeriesChart title={title} series={series} unit={metric.unit} range={range} height={114} legend={series.length > 1} />
      </div>
    </div>
  );
}

/**
 * What the component catalog brings to a middleware instance: its key metrics, drawn from the one
 * scrape target that reports it, and the skills to troubleshoot it with, each a question to the assistant.
 */
export function ComponentPack({ subtype, labels, ambiguous, subject, range }: { range: TimeRange; subtype: string; labels?: { job: string; instance: string }; ambiguous?: boolean; subject: PageSubject }) {
  const { t } = useTranslation('topology');
  const entry = catalogEntry(subtype);
  const role = entry?.role?.role.toLowerCase();
  const metrics = (entry?.family.metrics ?? []).filter(m => (m.roles?.length ? role !== undefined && m.roles.some(r => r.toLowerCase() === role) : true));
  const wanted = entry?.family.skills ?? [];
  const skills = useSkills();
  const usable = wanted.length > 0
    ? (skills.data?.items ?? []).filter(s => s.enabled && wanted.includes(s.name)).sort((a, b) => wanted.indexOf(a.name) - wanted.indexOf(b.name))
    : [];
  if (!entry) return null;
  const sel = labels ? `${exactly('job', labels.job)},${exactly('instance', labels.instance)}` : '';
  return (
    <>
      {sel && metrics.length > 0 && (
        // Hidden until one of its charts has data: the exporter may report none of them for this instance.
        <div className={`${section} [&:not(:has([data-metric-chart]))]:hidden`}>
          <h3 className={heading}>{t('pack.metrics')}</h3>
          <div className="flex flex-col gap-2.5">
            {metrics.map(metric => (
              <MetricChart key={metric.id} metric={metric} range={range} query={withSelector(metric.query, sel)}
                title={t(`componentMetric.${entry.family.family}.${metric.id}`, { defaultValue: metric.title })} />
            ))}
          </div>
        </div>
      )}
      {!sel && ambiguous && metrics.length > 0 && (
        <div className={section}>
          <h3 className={heading}>{t('pack.metrics')}</h3>
          <p className="text-xs leading-5 text-muted">{t('pack.ambiguous')}</p>
        </div>
      )}
      {usable.length > 0 && (
        <div className={section}>
          <h3 className={heading}>{t('pack.skills')}</h3>
          <div className="flex flex-wrap gap-1.5">
            {usable.map(skill => {
              const title = skill.display_title || skill.title || skill.name;
              const desc = skill.display_description || skill.description || '';
              return (
                <Tooltip key={skill.name} content={desc} disabled={!desc}>
                  <button
                    type="button"
                    onClick={() => askAssistant({ subject, question: t('pack.ask', { skill: title, name: subject.name }) })}
                    className="motion-fast inline-flex h-7 items-center gap-1 rounded-lg border border-line-strong px-2.5 text-xs font-medium text-fg transition-colors hover:bg-panel-2"
                  >
                    <Sparkles size={12} aria-hidden className="text-accent-fg" />
                    {title}
                  </button>
                </Tooltip>
              );
            })}
          </div>
        </div>
      )}
    </>
  );
}
