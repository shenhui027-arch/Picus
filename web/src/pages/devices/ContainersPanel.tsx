import { BarChart3, ChevronDown, ChevronUp, TriangleAlert } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { DetailGrid } from '../../../packages/ui/src/detail.js';
import { Badge, BlockError, Button, buttonClass, Drawer, HierarchyTreemapChart, HorizontalBarChart, Segmented, StackBar, useKept, StatusPill, Table, TBody, Td, Th, THead, Tooltip, Tr, type ChartSegment, type HierarchyNode, type Tone } from '../../ui';
import { HomePanel } from '../home/parts';
import { byObject, restartDays, useRestarts } from '../restarts/api';
import { markOf, RestartMark } from '../restarts/RestartMark';
import { ChartWorkspace } from '../../ui/chart/ChartWorkspace';
import { TrendScope } from '../telemetry/TrendScope';
import { formatCpuCores, ResourceTrends } from '../topology/ResourceTrends';
import { useHostContainers, type ContainerPort, type HostContainers } from './api';
import { Missing, Rows } from './blocks';
import { nodeHref } from './HostWorkloads';
import { formatAt, formatBytes } from './format';

const stateTone: Record<string, Tone> = { running: 'ok', restarting: 'warn', dead: 'bad' };
const knownStates = ['running', 'created', 'exited', 'paused', 'restarting', 'dead', 'unknown'];
const maxPorts = 3;
/** Rows shown before the list is opened in full: a host can hold hundreds of containers. */
const previewRows = 12;

/** "8080→80/tcp", or "80/tcp" for a port the container exposes without publishing it. */
function portText(port: ContainerPort): string {
  const inside = `${port.container_port}/${port.protocol}`;
  return port.host_port ? `${port.host_port}→${inside}` : inside;
}

function Ports({ ports }: { ports: ContainerPort[] | null }) {
  const { t } = useTranslation('devices');
  if (!ports || ports.length === 0) return <span className="text-xs text-muted">{t(ports ? 'containers.noPorts' : 'containers.portsUnknown')}</span>;
  // A port published on IPv4 and IPv6 is listed twice by the runtime; it reads as one.
  const all = [...new Set(ports.map(portText))];
  const shown = all.slice(0, maxPorts).join(', ');
  return (
    <Tooltip content={all.join(', ')}>
      <span tabIndex={0} className="whitespace-nowrap rounded-sm font-mono text-xs outline-offset-2">
        {shown}
        {all.length > maxPorts && <span className="ml-1 text-muted">{t('containers.more', { count: all.length - maxPorts })}</span>}
      </span>
    </Tooltip>
  );
}

/** The one sentence for how collection stands when it did not succeed (off, failed, never reported), or that the list was empty. */
function StateLine({ data, panel = false, historical }: { data: HostContainers; panel?: boolean; historical?: boolean }) {
  const { t } = useTranslation('devices');
  const line = 'text-[13px] leading-5';
  switch (data.state) {
    case 'not_enabled':
      return panel ? <Missing>{t('containers.notEnabled')}</Missing> : <p className={`${line} text-muted`}>{t('containers.notEnabled')}</p>;
    case 'failed': {
      const reason = t(`containers.reason.${data.reason}`, { defaultValue: data.reason || t('containers.reason.unknown') });
      const msg = data.detail ? `${t('containers.failed', { reason })}: ${data.detail}` : t('containers.failed', { reason });
      return panel ? (
        <BlockError message={msg} />
      ) : (
        <BlockError message={msg} className="px-0 py-1" />
      );
    }
    case 'unknown':
      if (data.items.length) return <p className={`${line} text-muted`}>{t('containers.unconfirmed')}</p>;
      return panel ? <Missing>{t('containers.unknown')}</Missing> : <p className={`${line} text-dim`}>{t('containers.unknown')}</p>;
    default: {
      const empty = t(historical ? 'containers.noneRecorded' : 'containers.none');
      return panel ? <Missing>{empty}</Missing> : <p className={`${line} text-muted`}>{empty}</p>;
    }
  }
}

/** The containers on one host, as its Edge last listed them. */
export function ContainersPanel({ deviceId, timezone, variant = 'section', offline = false, previewLimit, hideChart = false }: { deviceId: number; timezone: string | undefined; variant?: 'section' | 'panel'; offline?: boolean; previewLimit?: number; hideChart?: boolean }) {
  const { t } = useTranslation('devices');
  const query = useHostContainers(deviceId);
  const data = query.data;
  const [expanded, setExpanded] = useState(false);
  const [chartsOpen, setChartsOpen] = useState(false);
  // The host's restart records, shared with its restarts panel: each container carries its own count.
  const restarts = byObject(useRestarts({ deviceIds: [deviceId] }).data?.items);
  const all = data?.items ?? [];
  const [selected, setSelected] = useState<number | null>(null);
  const [resourceMode, setResourceMode] = useState<'cpu' | 'memory'>('cpu');
  const [chartView, setChartView] = useState<'bar' | 'treemap'>('bar');
  const active = all.find(item => item.id === selected);
  const detail = useKept(active);
  const limit = previewLimit ?? previewRows;
  const items = expanded ? all : all.slice(0, limit);
  const refreshStale = data && query.isError ? t('stale') : undefined;

  // The API returns retained topology records even when the latest collection failed.
  const historical = data && (offline || data.state !== 'collected' || data.stale || query.isError);
  const running = all.filter(item => item.state === 'running').length;
  const exited = all.filter(item => item.state === 'exited').length;
  const other = all.length - running - exited;
  const statusSegments: ChartSegment[] = [
    { value: running, tone: historical ? 'neutral' : 'ok', label: t(historical ? 'containers.wasRunning' : 'containers.running', { count: running }) },
    { value: exited, tone: 'neutral', label: t('containers.exited', { count: exited }) },
    { value: other, tone: 'warn', label: t('containers.other', { count: other }) },
  ];
  const hasCpuSample = useMemo(() => all.some(c => c.sample?.cpu_cores !== null && c.sample?.cpu_cores !== undefined && Number.isFinite(c.sample.cpu_cores)), [all]);
  const hasMemSample = useMemo(() => all.some(c => c.sample?.memory_bytes !== null && c.sample?.memory_bytes !== undefined && Number.isFinite(c.sample.memory_bytes)), [all]);
  const effectiveMode = resourceMode === 'cpu' && !hasCpuSample && hasMemSample ? 'memory' : resourceMode === 'memory' && !hasMemSample && hasCpuSample ? 'cpu' : resourceMode;
  const topContainers = useMemo(() => {
    const field = effectiveMode === 'cpu' ? 'cpu_cores' : 'memory_bytes';
    return all
      .filter(c => {
        const v = c.sample?.[field];
        return v !== null && v !== undefined && Number.isFinite(v);
      })
      .sort((a, b) => (b.sample?.[field] ?? 0) - (a.sample?.[field] ?? 0))
      .slice(0, 8)
      .map(c => {
        const raw = c.sample?.[field] ?? 0;
        const value = effectiveMode === 'cpu' ? Number(raw.toFixed(3)) : Number((raw / (1024 * 1024)).toFixed(1));
        return {
          key: String(c.id),
          label: c.name || c.container_id.slice(0, 12),
          value,
          tone: (historical ? 'neutral' : stateTone[c.state] ?? 'accent') as Tone,
          detail: effectiveMode === 'cpu'
            ? `${formatCpuCores(raw)}`
            : formatBytes(raw),
        };
      });
  }, [all, effectiveMode, historical]);
  const treemapNodes = useMemo<HierarchyNode[]>(() => {
    const field = effectiveMode === 'cpu' ? 'cpu_cores' : 'memory_bytes';
    const byGroup = new Map<string, HierarchyNode[]>();
    for (const c of all) {
      const raw = c.sample?.[field];
      if (raw === null || raw === undefined || !Number.isFinite(raw) || raw <= 0) continue;
      const value = effectiveMode === 'cpu' ? Number(raw.toFixed(3)) : Number((raw / (1024 * 1024)).toFixed(1));
      const groupKey = c.namespace || t('containers.otherGroup');
      const bucket = byGroup.get(groupKey) ?? [];
      bucket.push({
        key: String(c.id),
        name: c.name || c.container_id.slice(0, 12),
        value,
        tone: (historical ? 'neutral' : stateTone[c.state] ?? 'accent') as Tone,
        detail: effectiveMode === 'cpu' ? formatCpuCores(raw) : formatBytes(raw),
      });
      byGroup.set(groupKey, bucket);
    }
    if (byGroup.size === 1) {
      const [onlyGroup] = byGroup.values();
      return onlyGroup.sort((a, b) => (b.value ?? 0) - (a.value ?? 0));
    }
    return Array.from(byGroup.entries()).map(([name, children]) => ({
      key: `ns:${name}`,
      name,
      children: children.sort((a, b) => (b.value ?? 0) - (a.value ?? 0)),
    }));
  }, [all, effectiveMode, historical, t]);
  const hasChartData = !hideChart && (hasCpuSample || hasMemSample) && (topContainers.length > 0 || treemapNodes.length > 0);
  const summary = data && all.length > 0 && (
    <div className={variant === 'panel' ? 'flex flex-col gap-2 border-b border-panel-2 px-4 py-2.5' : 'flex flex-col gap-2'}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[13px] tabular-nums text-muted">
        <span className="font-medium text-fg">{t(historical ? 'containers.history' : 'containers.records', { count: all.length })}</span>
        <span>{t(historical ? 'containers.wasRunning' : 'containers.running', { count: running })}</span>
        <span>{t('containers.exited', { count: exited })}</span>
        {other > 0 && <span>{t('containers.other', { count: other })}</span>}
        {hasChartData && (
          <Button size="sm" variant="ghost" className="ml-auto" aria-expanded={chartsOpen} onClick={() => setChartsOpen(v => !v)}>
            <BarChart3 size={14} aria-hidden />
            <span>{t('containers.topResources')}</span>
            {chartsOpen ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
          </Button>
        )}
      </div>
      <StackBar subject={`containers:${deviceId}:state`} segments={statusSegments} />
      {hasChartData && chartsOpen && (() => {
        const chartControls = (
          <div className="flex flex-wrap items-center gap-1.5">
            {treemapNodes.length > 0 && (
              <Segmented<'bar' | 'treemap'>
                size="xs"
                label={t('containers.treemapTitle')}
                value={chartView}
                onChange={setChartView}
                options={[
                  { value: 'bar', label: t('containers.chartBar') },
                  { value: 'treemap', label: t('containers.chartTreemap') },
                ]}
              />
            )}
            {hasCpuSample && hasMemSample && (
              <Segmented<'cpu' | 'memory'>
                size="xs"
                label={t('containers.topResources')}
                value={effectiveMode}
                onChange={setResourceMode}
                options={[
                  { value: 'cpu', label: t('columns.cpu') },
                  { value: 'memory', label: t('columns.memory') },
                ]}
              />
            )}
          </div>
        );
        return (
          <div className="pt-1">
            {chartView === 'treemap' && treemapNodes.length > 0 ? (
              <HierarchyTreemapChart
                sourceKey={`containers-share:${deviceId}:${effectiveMode}`}
                title={t('containers.treemapTitle')}
                ariaLabel={t('containers.treemapTitle')}
                nodes={treemapNodes}
                unit={effectiveMode === 'cpu' ? 'cores' : 'MiB'}
                height={200}
                extra={chartControls}
                onNodeClick={key => {
                  const id = Number(key);
                  if (Number.isSafeInteger(id) && id > 0) setSelected(id);
                }}
              />
            ) : (
              <HorizontalBarChart
                sourceKey={`containers:${deviceId}:${effectiveMode}`}
                title={t('containers.topResources')}
                ariaLabel={t('containers.topResources')}
                unit={effectiveMode === 'cpu' ? '' : 'MiB'}
                items={topContainers}
                height={Math.max(120, Math.min(220, topContainers.length * 24 + 28))}
                onItemClick={key => setSelected(Number(key))}
                extra={chartControls}
              />
            )}
          </div>
        );
      })()}
      {data.state !== 'collected' && <StateLine data={data} />}
      {data.observed_at && <p className="text-xs tabular-nums text-muted">{t('containers.observedAt', { time: formatAt(data.observed_at, timezone) })}</p>}
    </div>
  );
  const notice = data && (data.stale || data.dropped > 0) && (
    <span className="flex flex-wrap items-center gap-2 text-xs font-normal text-muted">
      {data.dropped > 0 && <span>{t('containers.dropped', { count: data.dropped })}</span>}
      {data.stale && <Badge>{t('containers.stale')}</Badge>}
    </span>
  );

  const stateLabel = (state: string) => historical && state === 'running'
    ? t('containers.previouslyRunning')
    : t(`containers.state.${knownStates.includes(state) ? state : 'unknown'}`);
  const table = data && items.length > 0 && (
    <Table aria-label={t('containers.title')} className="[--picus-badge-min-width:4.5em]">
      <THead>
        <tr>
          <Th>{t('containers.columns.name')}</Th>
          <Th align="center" className="whitespace-nowrap">{t(historical ? 'containers.columns.recordedState' : 'containers.columns.state')}</Th>
          <Th align="right" className="whitespace-nowrap">{t('columns.cpu')} · {t('columns.memory')}</Th>
          <Th className="hidden @[620px]:table-cell">{t('containers.columns.image')}</Th>
          <Th className="hidden @[1000px]:table-cell">{t('containers.columns.started')}</Th>
          <Th className="hidden @[820px]:table-cell">{t('containers.columns.ports')}</Th>
        </tr>
      </THead>
      <TBody>
        {items.map((item, index) => (
          <Tr key={item.id} className={index >= limit ? 'ui-reveal' : undefined}>
            <Td className="max-w-[36cqi] @[520px]:max-w-[180px]">
              <span className="flex min-w-0 items-center gap-1.5">
                <Tooltip content={item.container_id}>
                  <button type="button" aria-haspopup="dialog" onClick={() => setSelected(item.id)}
                    className="motion-fast min-w-0 cursor-pointer truncate rounded-sm text-left font-mono text-xs font-medium text-accent-fg outline-offset-2 transition-colors hover:text-accent-text hover:underline">{item.name || item.container_id}</button>
                </Tooltip>
                <RestartMark mark={markOf(restarts.get(`container/${deviceId}/${item.container_id}`))} days={restartDays} />
              </span>
              {item.pod && (() => {
                const podLabel = item.namespace ? `${item.namespace}/${item.pod}` : item.pod;
                return (
                  <Tooltip content={podLabel}>
                    <span tabIndex={0} className="block truncate rounded-sm text-xs text-muted outline-offset-2">{podLabel}</span>
                  </Tooltip>
                );
              })()}
            </Td>
            <Td align="center">
              <StatusPill tone={historical ? 'neutral' : stateTone[item.state] ?? 'neutral'}>
                {stateLabel(item.state)}
              </StatusPill>
            </Td>
            <Td align="right" className="text-xs tabular-nums">
              {item.sample ? (
                <Tooltip content={formatAt(item.sample.at, timezone)}>
                  <span tabIndex={0} className="inline-flex flex-col items-end whitespace-nowrap rounded-sm outline-offset-2 @[480px]:flex-row @[480px]:gap-2">
                    <span>{item.sample.cpu_cores === null ? '—' : t('resources.cores', { count: item.sample.cpu_cores, value: formatCpuCores(item.sample.cpu_cores) })}</span>
                    <span className="@[480px]:min-w-16">{item.sample.memory_bytes === null ? '—' : formatBytes(item.sample.memory_bytes)}</span>
                  </span>
                </Tooltip>
              ) : <span className="text-dim">—</span>}
            </Td>
            <Td className="hidden max-w-[200px] @[620px]:table-cell">
              {item.image ? (
                <Tooltip content={item.image}>
                  <span tabIndex={0} className="block truncate rounded-sm font-mono text-xs text-muted outline-offset-2">{item.image}</span>
                </Tooltip>
              ) : (
                <span className="block truncate font-mono text-xs text-muted">{t('containers.dash')}</span>
              )}
            </Td>
            <Td className="hidden whitespace-nowrap text-xs text-muted @[1000px]:table-cell">
              {item.started_at ? formatAt(item.started_at, timezone) : <span className="text-dim">{t('containers.dash')}</span>}
            </Td>
            <Td className="hidden @[820px]:table-cell"><Ports ports={item.ports} /></Td>
          </Tr>
        ))}
      </TBody>
    </Table>
  );

  const drawer = (
    <Drawer open={!!active} onClose={() => setSelected(null)}
      title={<span className="[overflow-wrap:anywhere]">{detail?.name || detail?.container_id}</span>}
      meta={detail && <StatusPill tone={historical ? 'neutral' : stateTone[detail.state] ?? 'neutral'}>{stateLabel(detail.state)}</StatusPill>}
      footer={detail && <Link className={buttonClass()} to={nodeHref({ id: detail.id, kind: 'container' })}>{t('middleware.jump.topology')}</Link>}>
      {detail && (
        <div className="space-y-4 p-4 sm:p-5">
          {historical && <p role="status" className="text-[13px] text-warn">{t('containers.historicalHint')}</p>}
          <ChartWorkspace scope={'container:' + detail.id} onAsk={() => setSelected(null)}>
            <TrendScope nodeId={detail.id} title={detail.name || detail.container_id}>
              <ResourceTrends nodeId={detail.id} />
            </TrendScope>
          </ChartWorkspace>
          <DetailGrid missing={t('values.missing')} fields={[
            { label: t('containers.id'), value: <span className="font-mono text-xs">{detail.container_id}</span>, fullWidth: true },
            { label: t('containers.columns.image'), value: detail.image || null, fullWidth: true },
            { label: t('containers.runtime'), value: detail.runtime || null },
            { label: t('containers.columns.started'), value: detail.started_at ? formatAt(detail.started_at, timezone) : null },
            { label: t('containers.columns.ports'), fullWidth: true,
              value: detail.ports?.length ? [...new Set(detail.ports.map(portText))].join(', ') : t(detail.ports ? 'containers.noPorts' : 'containers.portsUnknown') },
            { label: t('service.namespace'), value: detail.namespace || null },
            { label: 'Pod', value: detail.pod || null },
          ]} />
          {data?.observed_at && <p className="text-xs text-muted">{t('containers.observedAt', { time: formatAt(data.observed_at, timezone) })}</p>}
        </div>
      )}
    </Drawer>
  );

  const expandToggle = all.length > limit && (
    <Button size="sm" className="w-fit" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      {expanded ? t('containers.showLess') : t('containers.showAll', { count: all.length })}
    </Button>
  );

  if (variant === 'panel') {
    return (
      <HomePanel title={t('containers.title')} warning={refreshStale} action={notice}>
        {query.isPending && <Rows count={3} height="h-7" />}
        {query.isError && !data && <BlockError message={t('containers.loadFailed', { reason: query.error.message })} onRetry={() => void query.refetch()} />}
        {data && all.length === 0 && <StateLine data={data} panel historical={historical} />}
        {summary}
        {table && <div className="ui-reveal @container max-h-[420px] overflow-auto">{table}</div>}
        {drawer}
        {expandToggle && <div className="border-t border-panel-2 px-4 py-2.5">{expandToggle}</div>}
      </HomePanel>
    );
  }

  return (
    <div className="flex flex-col gap-1.5 border-t border-panel-2 pt-3 first:border-t-0 first:pt-0">
      <h3 className="flex min-h-6 flex-wrap items-center gap-1.5 text-[13px] font-semibold leading-5 text-muted">
        <span>{t('containers.title')}</span>
        {refreshStale && (
          <Tooltip content={refreshStale}>
            <span tabIndex={0} aria-label={refreshStale} className="ui-reveal grid size-5 place-items-center rounded text-warn">
              <TriangleAlert size={13} aria-hidden />
            </span>
          </Tooltip>
        )}
        {notice && <span className="ml-auto">{notice}</span>}
      </h3>

      {query.isPending && (
        <div role="status" aria-label={t('containers.loading')} className="flex flex-col gap-1.5">
          {[0, 1, 2].map(row => <span key={row} aria-hidden className="ui-skeleton h-7 rounded-md" />)}
        </div>
      )}
      {query.isError && !data && (
        <BlockError message={t('containers.loadFailed', { reason: query.error.message })} onRetry={() => void query.refetch()} retryLabel={t('list.retry')} className="px-0 py-1" />
      )}
      {data && all.length === 0 && <StateLine data={data} historical={historical} />}
      {summary}
      {table && <div className="ui-reveal @container -mx-4 max-h-[420px] overflow-auto">{table}</div>}
      {drawer}
      {expandToggle}
    </div>
  );
}
