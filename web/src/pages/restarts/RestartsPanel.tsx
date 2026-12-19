import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { CheckList, FactList } from '../../../packages/ui/src/detail.js';
import { StatusLabel } from '../../../packages/ui/src/data.js';
import { dayKey, formatClock, formatDateTime, formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, BlockError, Button, ScrollFade, Tooltip, useArrivals, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { Missing } from '../devices/blocks';
import { HomePanel, Quiet, SkeletonRows } from '../home/parts';
import { restartDays, useRestarts, type Coverage, type FormCoverage, type RestartRecord, type RestartScope } from './api';

type T = ReturnType<typeof useTranslation>['t'];

/** Rows shown before the list is opened in full. */
const previewRows = 6;

/** "7 秒", "2 分 5 秒", "1 小时 3 分": a downtime, to the second while it is short. */
function downtimeText(ms: number, t: T): string {
  const seconds = Math.max(0, Math.round(ms / 1000));
  if (seconds < 60) return t('restarts:duration.seconds', { count: seconds });
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return t('restarts:duration.minutes', { minutes, seconds: seconds % 60 });
  return t('restarts:duration.hours', { hours: Math.floor(minutes / 60), minutes: minutes % 60 });
}

/** "被信号终止 · KILL", "非零退出 · 1", "内存不足被杀": how it went down, in words. */
export function reasonText(record: RestartRecord, t: T): string {
  const reason = t(`restarts:reason.${record.reason}`, { defaultValue: record.reason });
  const detail = record.signal || (record.exit_code !== null && record.reason === 'exit-code' ? String(record.exit_code) : '');
  return detail ? `${reason} · ${detail}` : reason;
}

/** The tone of a record: abnormal ones stand out, a person's restart does not. */
const recordTone = (record: RestartRecord): Tone => (record.gave_up ? 'bad' : record.abnormal ? 'warn' : 'neutral');

/** Combine types only when their entire history in this window agrees. */
export function coverageRows(forms: FormCoverage[]) {
  const rows = new Map<string, { info: FormCoverage; types: string[] }>();
  for (const info of forms) {
    const key = JSON.stringify([info.host, info.state, info.first_observed_at, info.through, info.intervals]);
    const row = rows.get(key) ?? { info, types: [] };
    row.types.push(info.form);
    rows.set(key, row);
  }
  return [...rows.values()];
}

/** The times appear in the rows. Give each cause once per host, even across separate gaps. */
export function coverageLines({ missing, forms }: Pick<Coverage, 'missing' | 'forms'>, t: T, language: string, singleHost: boolean) {
  const groups = new Map<string, { host: string; reason: string; forms: Set<string> }>();
  const checks = new Set<string>();
  const started = new Set(forms.filter(f => f.first_observed_at).map(f => f.host + f.form));
  for (const gap of missing ?? []) {
    const code = gap.reason === 'not_observed_yet' && !started.has(gap.host + gap.form) ? 'unreported' : gap.reason.replace(':', '_') || 'unreported';
    checks.add(code === 'retention' ? 'retention' : code === 'not_observed_yet' ? 'history' : gap.form);
    const keys = [`restarts:coverage.reason.${code}`];
    if (gap.form === 'pod') keys.push(`errors:kube.reason.${gap.reason}`);
    const reason = t(keys, { defaultValue: gap.detail || gap.reason, resource: 'Pod', status: gap.detail ?? '' });
    const key = JSON.stringify([gap.host, reason]);
    const group = groups.get(key) ?? { host: gap.host_name || gap.host, reason, forms: new Set<string>() };
    group.forms.add(t(`restarts:form.${gap.form}`));
    groups.set(key, group);
  }
  const list = new Intl.ListFormat(language);
  const lines = Array.from(groups.values(), ({ host, forms, reason }) => {
    const form = list.format(forms);
    return singleHost ? t('restarts:coverage.localLine', { form, reason }) : t('restarts:coverage.line', { host, form, reason });
  });
  return { lines, checks: [...checks] };
}

function CollectionDetails({ coverage, singleHost, to }: { coverage: Coverage; singleHost: boolean; to: string }) {
  const { t, i18n } = useTranslation('restarts');
  const timezone = useTimezone();
  if (!coverage.forms.length) return <Missing>{t('coverage.unknown')}</Missing>;
  const list = new Intl.ListFormat(i18n.language);
  const { lines: gaps, checks } = coverageLines(coverage, t, i18n.language, singleHost);
  const { through } = coverage;
  const intervalClock = (at: string, date: boolean) => (
    <time dateTime={at} className="inline-block">{formatDateTime(at, timezone, {
      ...(date ? { month: '2-digit', day: '2-digit' } : {}), hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
    })}</time>
  );
  const clock = (at: string | null) => at ? <time dateTime={at}>{formatClock(at, timezone, true)}</time> : t('coverage.unknownTime');
  const heading = coverage.state === 'observed' && !through ? t('coverage.result.syncing')
    : coverage.state === 'observed' && through && Date.parse(through) < Date.parse(to)
    ? t('coverage.syncing', { time: formatRecent(through, timezone) }) : t(`coverage.${coverage.state}`);
  return (
    <details className="border-b border-panel-2 px-4 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
      <summary className={cx('motion-fast cursor-pointer py-2 font-medium transition-colors hover:text-accent-fg pointer-coarse:min-h-11', gaps.length > 0 && 'text-warn')}>{heading}</summary>
      <div className="divide-y divide-panel-2 pb-2">
        <CheckList aria-label={heading} items={coverageRows(coverage.forms).map(({ info, types }) => {
          const state = info.state === 'observed' && (!info.through || Date.parse(info.through) < Date.parse(to)) ? 'syncing' : info.state;
          return {
            key: info.host + info.form,
            label: <>{!singleHost && `${info.host_name || info.host} · `}{list.format(types.map(type => t(`form.${type}`)))}</>,
            status: <StatusLabel tone={state === 'observed' ? 'ok' : state === 'partial' ? 'warn' : 'neutral'}>{t(`coverage.result.${state}`)}</StatusLabel>,
            detail: <FactList facts={[
              { label: t('coverage.first'), value: clock(info.first_observed_at) },
              { label: t('coverage.last'), value: clock(info.through) },
              { label: t('coverage.intervals'), value: !info.intervals.length ? t('coverage.noInterval') : (
                <div className="max-h-36 overflow-y-auto">
                  {info.intervals.map(({ from, to }) => (
                    <div key={from}>{intervalClock(from, true)} – {intervalClock(to, dayKey(from, timezone) !== dayKey(to, timezone))}</div>
                  ))}
                </div>
              ) },
            ]} />,
          };
        })} />
        {gaps.length > 0 && (
          <div className="pt-2">
            {gaps.map((line, index) => <p key={index}>{line}</p>)}
            <p className="mt-1 font-medium text-fg">{t('coverage.verify')}</p>
            {checks.map(check => <p key={check}>{t(`coverage.check.${check}`)}</p>)}
          </div>
        )}
      </div>
    </details>
  );
}

const dotFill: Record<Tone, string> = { ok: 'bg-ok', warn: 'bg-warn', bad: 'bg-bad', info: 'bg-info', accent: 'bg-accent-fg', neutral: 'bg-line-strong' };

function Row({ record, arrived, timezone }: { record: RestartRecord; arrived: boolean; timezone: string | undefined }) {
  const { t } = useTranslation('restarts');
  const at = record.up_at ?? record.down_at;
  // The heading dates the restart; a time on another day than that carries its own date.
  const clock = (value: string) => formatClock(value, timezone, !!at && dayKey(value, timezone) !== dayKey(at, timezone));
  const down = record.down_at
    ? (record.precision === 'down_upper_bound' ? t('row.downBefore', { time: clock(record.down_at) }) : t('row.down', { time: clock(record.down_at) }))
    : t('row.downUnknown');
  // A missing recovery time is not a live check of the object.
  const up = record.up_at ? t('row.up', { time: clock(record.up_at) }) : t(record.gave_up ? 'row.notUp' : 'row.stillDown');
  const trigger = record.gave_up ? t('trigger.gaveUp') : record.up_at && t(`trigger.${record.trigger}`);
  const precision = record.precision === 'exact' ? '' : t(`precision.${record.precision}`);
  const tone = recordTone(record);
  return (
    <li
      className={cx(
        // The rail joins the rows into one line of time; the dot on it is the restart.
        'group relative grid grid-cols-[12px_minmax(0,1fr)] gap-x-2.5 py-2 pl-4 pr-4',
        'before:absolute before:bottom-0 before:left-[21.5px] before:top-0 before:w-px before:bg-line first:before:top-[15px] last:before:bottom-auto last:before:h-[15px] only:before:hidden',
        arrived && 'ui-reveal',
      )}
    >
      <span aria-hidden className="relative flex justify-center">
        <span className={cx('motion-base relative mt-[7px] size-2 rounded-full ring-[3px] ring-panel transition-transform group-hover:scale-125', dotFill[tone])} />
      </span>
      <div className="flex min-w-0 flex-col gap-0.5">
        <div className="flex min-w-0 items-center gap-2 text-[13px] leading-5">
          <Tooltip content={record.object_key}>
            <span tabIndex={0} className="min-w-0 truncate font-mono font-medium outline-offset-2">{record.name}</span>
          </Tooltip>
          {at && <time dateTime={at} className="ml-auto shrink-0 whitespace-nowrap text-xs tabular-nums text-muted">{formatRecent(at, timezone)}</time>}
        </div>
        <span className={cx('text-xs leading-5 [overflow-wrap:anywhere]', tone === 'neutral' ? 'text-muted' : tone === 'bad' ? 'text-bad-text' : 'text-warn')}>{reasonText(record, t)}</span>
        <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs leading-5 text-muted">
          <span className="tabular-nums">{down}</span>
          <span aria-hidden className="text-dim">→</span>
          <span className="tabular-nums">{up}</span>
          {record.downtime_ms !== null && <span className="tabular-nums text-dim">· {t(record.precision === 'down_upper_bound' ? 'row.downtimeAtLeast' : 'row.downtime', { duration: downtimeText(record.downtime_ms, t) })}</span>}
        </div>
        <div className="flex min-w-0 flex-wrap items-center gap-1.5 pt-0.5">
          {trigger && <Badge tone={record.gave_up ? 'bad' : record.trigger === 'manual' ? 'neutral' : 'info'}>{trigger}</Badge>}
          <Tooltip content={t(`sourceHint.${record.source}`)}>
            <span tabIndex={0} className="rounded text-xs text-dim outline-offset-2">{t(`source.${record.source}`)}</span>
          </Tooltip>
          {precision && (
            <Tooltip content={t(`precisionHint.${record.precision}`)}>
              <span tabIndex={0} className="rounded text-xs text-dim underline decoration-dotted underline-offset-2 outline-offset-2">{precision}</span>
            </Tooltip>
          )}
          {record.restarts !== null && <span className="text-xs tabular-nums text-dim">{t('row.total', { count: record.restarts })}</span>}
          {record.missed > 0 && <span className="text-xs tabular-nums text-dim">{t('row.missed', { count: record.missed })}</span>}
          {record.incident_id !== null && (
            <Link to={`/incidents/${record.incident_id}`} className="motion-fast ml-auto inline-flex items-center rounded text-xs font-medium text-muted underline decoration-line-strong underline-offset-4 transition-colors hover:text-accent-fg focus-visible:text-accent-fg pointer-coarse:min-h-11">
              {t('row.incident', { id: record.incident_id })}
            </Link>
          )}
        </div>
      </div>
    </li>
  );
}

/**
 * The restarts of one page's objects in the last `restartDays` days, newest first: when each went
 * down and came back, why, and how sure the times are. An empty list says whether that is because
 * nothing restarted or because nothing could be watched.
 */
export function RestartsPanel({ scope, className }: { scope: RestartScope; className?: string }) {
  const { t } = useTranslation('restarts');
  const timezone = useTimezone();
  const query = useRestarts(scope);
  const [expanded, setExpanded] = useState(false);
  const data = query.data;
  const items = data?.items ?? [];
  const arrived = useArrivals(data ? items.map(item => item.id) : undefined);
  const abnormal = items.filter(item => item.abnormal).length;
  const singleHost = scope.deviceIds?.length === 1 && !scope.nodeIds?.length && !scope.clusterIds?.length;
  const complete = data?.coverage.state === 'observed' && data.coverage.through && Date.parse(data.coverage.through) >= Date.parse(data.to);
  const summary = (
    <div className="flex flex-wrap items-baseline gap-x-2 text-xs tabular-nums text-muted">
      {abnormal > 0 && <span className="text-warn">{t('abnormal', { count: abnormal })}</span>}
      <span>{t('window', { count: restartDays })}</span>
    </div>
  );
  const shown = expanded ? items : items.slice(0, previewRows);
  return (
    <HomePanel title={t('title')} hint={t(singleHost ? 'hostHint' : 'hint', { count: restartDays })} action={summary} className={className}>
      {data && query.isError && <Missing>{t('stale')}</Missing>}
      {data && <CollectionDetails coverage={data.coverage} singleHost={singleHost} to={data.to} />}
      {data ? (
        items.length === 0 ? (
          complete && !query.isError ? <Quiet>{t('none', { count: restartDays })}</Quiet>
            : data.coverage.forms.some(f => f.intervals.length) ? <Missing>{t('noRecords')}</Missing> : null
        ) : (
          <div className="flex flex-col pb-1.5 pt-1">
            <ScrollFade className="max-h-[320px]">
              <ol aria-label={t('title')}>
                {shown.map((record, index) => <Row key={record.id} record={record} arrived={arrived(record.id) || index >= previewRows} timezone={timezone} />)}
              </ol>
            </ScrollFade>
            {data.total > items.length && <p className="px-4 pt-1 text-xs text-dim">{t('capped', { count: items.length, total: data.total })}</p>}
            {items.length > previewRows && (
              <Button size="sm" className="mx-4 mt-1 w-fit" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
                {expanded ? t('showLess') : t('showAll', { count: items.length })}
              </Button>
            )}
          </div>
        )
      ) : query.isError ? (
        <BlockError message={query.error.message} onRetry={() => void query.refetch()} />
      ) : (
        <SkeletonRows rows={2} lead />
      )}
    </HomePanel>
  );
}
