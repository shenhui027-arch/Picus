import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useMemo, useRef, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatDateTime, formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, Drawer, EmptyState, HorizontalBarChart, LegendItem, SkeletonRows, Spinner, StackBar, Swap, Tooltip, useKept, type ChartSegment, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { isRunActive, useRun, type RunDetail, type RunDevice, type RunStatus } from './api';
import { detailText, formatActualMs, formatRunDuration, scanTone, skipReasonText, useRuleText } from './parts';

const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();

const runStatusTone = (status: RunStatus, failedDevices = 0): Tone => {
  switch (status) {
    case 'queued':
      return 'neutral';
    case 'running':
      return 'info';
    case 'done':
      return failedDevices > 0 ? 'warn' : 'ok';
    case 'failed':
      return 'bad';
  }
};

export function RunStatusBadge({ status, failedDevices }: { status: RunStatus; failedDevices: number }) {
  const { t } = useTranslation('security');
  const badge = <Badge tone={runStatusTone(status, failedDevices)}>{t(`runs.status.${status}`)}</Badge>;
  if (status === 'done' && failedDevices > 0) {
    return (
      <Tooltip content={t('runs.failedHostsTip', { count: failedDevices })}>
        <span tabIndex={0} onClick={stop} className="inline-flex cursor-help rounded outline-offset-2">
          {badge}
        </span>
      </Tooltip>
    );
  }
  return badge;
}

function StatItem({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-xs text-dim">{label}</span>
      <span className="text-sm font-semibold tabular-nums text-fg">{children}</span>
    </div>
  );
}

function DeviceRow({ device }: { device: RunDevice }) {
  const { t } = useTranslation('security');
  const ruleText = useRuleText();
  const skipped = device.skipped ?? [];
  const statusBadge = <Badge tone={scanTone[device.status]}>{t(`scan.${device.status}`)}</Badge>;

  return (
    <li className="flex flex-col gap-1.5 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px]">
        <Link
          to={`/devices/hosts/${device.device_id}`}
          className="motion-fast min-w-0 flex-1 truncate rounded font-mono font-medium text-accent-fg transition-colors hover:text-accent-text hover:underline"
        >
          {device.device_name}
        </Link>
        {device.detail ? (
          <Tooltip content={detailText(device.detail, t)}>
            <span tabIndex={0} className="inline-flex cursor-help rounded outline-offset-2">{statusBadge}</span>
          </Tooltip>
        ) : (
          statusBadge
        )}
        <span className="w-16 shrink-0 text-right text-xs tabular-nums text-muted">
          {device.duration_ms > 0 ? formatActualMs(device.duration_ms) : '—'}
        </span>
        <span className={cx('shrink-0 whitespace-nowrap text-right text-xs tabular-nums', device.new_count > 0 ? 'font-semibold text-warn' : 'text-dim')}>
          {t('tasks.newStat', { count: device.new_count })}
        </span>
      </div>

      {device.detail && device.status === 'failed' && (
        <p className="m-0 font-mono text-xs text-bad-text">{detailText(device.detail, t)}</p>
      )}

      {skipped.length > 0 && (
        <ul className="m-0 flex list-none flex-col gap-1 rounded-md bg-bg/50 px-2.5 py-1.5 text-xs">
          {skipped.map(entry => (
            <li key={`${entry.rule_id}:${entry.reason}`} className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
              <span className="font-medium text-muted">{ruleText(entry.rule_id).title}</span>
              <span className="text-dim">{skipReasonText(entry.reason, t)}</span>
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

function RunBody({ detail, placeholder }: { detail: RunDetail; placeholder: boolean }) {
  const { t } = useTranslation('security');
  const active = isRunActive(detail);
  const devices = useMemo(() => detail.devices ?? [], [detail.devices]);

  const statusSegments = useMemo<ChartSegment[]>(() => {
    const counts = new Map<string, number>();
    for (const d of devices) counts.set(d.status, (counts.get(d.status) ?? 0) + 1);
    return (['ok', 'edge_outdated', 'offline', 'failed', 'pending'] as const)
      .map(st => ({ value: counts.get(st) ?? 0, tone: scanTone[st], label: t(`scan.${st}`) }))
      .filter(seg => seg.value > 0);
  }, [devices, t]);

  const durationItems = useMemo(
    () =>
      [...devices]
        .filter(d => d.duration_ms > 0)
        .sort((a, b) => b.duration_ms - a.duration_ms)
        .slice(0, 12)
        .map(d => ({
          key: String(d.device_id),
          label: d.device_name || `#${d.device_id}`,
          value: Number((d.duration_ms / 1000).toFixed(2)),
          tone: scanTone[d.status],
        })),
    [devices],
  );

  return (
    <div
      key={detail.id}
      className={cx('ui-swap motion-fast flex flex-col gap-4 px-5 py-4 transition-opacity', placeholder && 'opacity-60')}
    >
      <section className="grid grid-cols-3 gap-x-4 gap-y-2.5 rounded-[10px] border border-line bg-bg/40 px-4 py-3 sm:grid-cols-6">
        <StatItem label={t('runs.summary.duration')}>
          {active ? (
            <span className="inline-flex items-center gap-1.5 text-accent-fg">
              <Spinner size={13} />
              {detail.duration_ms > 0 ? formatRunDuration(detail.duration_ms) : t('runs.status.running')}
            </span>
          ) : (
            formatRunDuration(detail.duration_ms)
          )}
        </StatItem>
        <StatItem label={t('runs.summary.devices')}>
          {active
            ? t('runs.progress', { done: formatNumber(detail.device_done), total: formatNumber(detail.device_total) })
            : formatNumber(detail.device_total)}
        </StatItem>
        <StatItem label={t('runs.summary.rules')}>
          {formatNumber(detail.rule_total)}
        </StatItem>
        <StatItem label={t('runs.summary.new')}>
          <span className={detail.new_count > 0 ? 'text-warn' : 'text-fg'}>
            {detail.new_count > 0 ? `+${formatNumber(detail.new_count)}` : '0'}
          </span>
        </StatItem>
        <StatItem label={t('runs.summary.open')}>
          {formatNumber(detail.open_count)}
        </StatItem>
        <StatItem label={t('runs.summary.failedDevices')}>
          <span className={detail.failed_devices > 0 ? 'text-bad-text' : 'text-fg'}>
            {formatNumber(detail.failed_devices)}
          </span>
        </StatItem>
      </section>

      {active && devices.length === 0 ? (
        <SkeletonRows rows={3} className="rounded-[10px] border border-line" />
      ) : devices.length === 0 ? (
        <p className="m-0 rounded-[10px] border border-line px-4 py-3 text-[13px] text-muted">{t('runs.noDevices')}</p>
      ) : (
        <>
          <section className="flex flex-col gap-3 rounded-[10px] border border-line bg-bg/30 px-4 py-3">
            {statusSegments.length > 0 && (
              <div className="flex flex-col gap-1.5">
                <span className="text-xs font-medium text-muted">{t('charts.deviceStatus')}</span>
                <StackBar subject={t('charts.deviceStatus')} segments={statusSegments} className="h-2" />
                <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5">
                  {statusSegments.map(seg => <LegendItem key={seg.label} segment={seg} />)}
                </div>
              </div>
            )}
            {devices.length >= 3 && durationItems.length > 0 && (
              <HorizontalBarChart
                sourceKey={`security-run-devices-${detail.id}`}
                title={t('charts.deviceDuration')}
                ariaLabel={t('charts.deviceDuration')}
                items={durationItems}
                unit="s"
                height={Math.max(140, Math.min(260, durationItems.length * 26 + 24))}
              />
            )}
          </section>
          <section className="overflow-hidden rounded-[10px] border border-line">
            <ul className="m-0 list-none p-0">
              {devices.map(device => (
                <DeviceRow key={device.device_id} device={device} />
              ))}
            </ul>
          </section>
        </>
      )}
    </div>
  );
}

export function RunDrawer({ id, onClose }: { id: number | null; onClose: () => void }) {
  const { t } = useTranslation('security');
  const client = useQueryClient();
  const timezone = useTimezone();
  const query = useRun(id);
  const kept = useKept(id !== null ? (query.data ?? null) : null);
  const keptId = useKept(id);
  const detail = id !== null ? (query.data ?? null) : kept;

  const wasActive = useRef(false);
  useEffect(() => {
    const active = isRunActive(query.data);
    if (wasActive.current && !active) {
      void client.invalidateQueries({ queryKey: ['host-security'] });
    }
    wasActive.current = active;
  }, [query.data, client]);

  const triggerText = detail
    ? detail.trigger === 'schedule'
      ? t('runs.triggerSchedule')
      : detail.triggered_by || t('runs.triggerManual')
    : '';

  return (
    <Drawer
      open={id !== null}
      onClose={onClose}
      width="w-[min(680px,100vw)]"
      title={detail ? (detail.task_name || t('runs.manualScan')) : keptId ? `#${keptId}` : ''}
      meta={detail && (
        <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] text-muted">
          <Swap token={`${detail.status}:${detail.failed_devices}`}>
            <RunStatusBadge status={detail.status} failedDevices={detail.failed_devices} />
          </Swap>
          <span>{triggerText}</span>
          <span aria-hidden className="text-dim">·</span>
          <span className="tabular-nums">{formatDateTime(detail.started_at ?? detail.created_at, timezone)}</span>
        </span>
      )}
    >
      {detail ? (
        <RunBody detail={detail} placeholder={query.isPlaceholderData} />
      ) : query.isPending ? (
        <div role="status" aria-label={t('common:loading')}><SkeletonRows rows={4} /></div>
      ) : query.isError ? (
        query.error instanceof ApiError && query.error.status === 404 ? (
          <EmptyState title={query.error.message} />
        ) : (
          <EmptyState
            tone="bad"
            title={t('runs.drawerFailed')}
            action={<Button size="sm" onClick={() => void query.refetch()}>{t('common:retry')}</Button>}
          >
            {query.error.message}
          </EmptyState>
        )
      ) : null}
    </Drawer>
  );
}
