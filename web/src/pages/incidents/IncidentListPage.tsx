import { useEffect } from 'react';
import { Link, useSearchParams } from 'react-router';
import { Button, EmptyState, FilterBox, Page, PageHeader, Pagination, Panel, WarningBanner } from '../../ui';
import { pageSize, useIncidents, useIngestStatus } from './api';
import { assigneeName, IncidentStatusPill, incidentDuration, SeverityBadge } from './parts';
import { formatDuration } from './time';

const statusOptions = [
  ['active', '处理中'],
  ['firing', '进行中'],
  ['acknowledged', '已认领'],
  ['resolved', '已恢复'],
  ['closed', '已关闭'],
  ['all', '全部'],
] as const;
const severities = ['P1', 'P2', 'P3', 'P4'];
const apiStatus: Record<string, string> = { active: 'firing,acknowledged', all: '' };
const defaultStatus = 'active';

const th = 'px-2 py-2 font-medium first:pl-4 last:pr-4';
const td = 'px-2 py-2.5 first:pl-4 last:pr-4';

/** The incident list. The filters and the page live in the URL so a reload keeps them. */
export function IncidentListPage() {
  const [params, setParams] = useSearchParams();
  const status = statusOptions.find(([value]) => value === params.get('status'))?.[0] ?? defaultStatus;
  const severity = severities.find(value => value === params.get('severity')) ?? '';
  const page = Math.max(1, Number(params.get('page')) || 1);
  const incidents = useIncidents({ status: apiStatus[status] ?? status, severity, page });

  const ingest = useIngestStatus();
  const notConfigured = ingest.data?.configured === false;

  // A page past the end (stale link, or rows were cleaned up) has nothing to show: move to the last page.
  const total = incidents.data?.total ?? 0;
  const stale = incidents.isPlaceholderData;
  useEffect(() => {
    const last = Math.max(1, Math.ceil(total / pageSize));
    if (!stale && total > 0 && page > last) {
      const next = new URLSearchParams(params);
      if (last === 1) next.delete('page');
      else next.set('page', String(last));
      setParams(next, { replace: true });
    }
  }, [stale, total, page, params, setParams]);

  function update(changes: Record<string, string>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(changes)) {
      if (value === '' || value === '1' || (key === 'status' && value === defaultStatus)) next.delete(key);
      else next.set(key, value);
    }
    setParams(next);
  }
  const filtered = status !== 'all' || severity !== '';

  return (
    <Page>
      <PageHeader title="告警与事件" description="告警按归并键合并成事件：同一个问题反复触发只算一个事件，人在事件上认领、标记恢复和关闭。" />
      {notConfigured && (
        <WarningBanner title="告警接入尚未配置">
          平台没有设置 <code className="font-mono text-xs">PICUS_ALERT_WEBHOOK_TOKEN</code>，Alertmanager 发来的告警会全部被拒收。在 <code className="font-mono text-xs">deploy/.env</code> 里设置这个变量（一串随机字符），然后重新执行 docker compose up -d，让 picus 和 Alertmanager 用上它。
        </WarningBanner>
      )}
      <div className="flex flex-wrap gap-2">
        <FilterBox label="状态">
          <select aria-label="状态" value={status} onChange={event => update({ status: event.target.value, page: '' })} className="bg-transparent outline-none">
            {statusOptions.map(([value, label]) => <option key={value} value={value} className="bg-panel">{label}</option>)}
          </select>
        </FilterBox>
        <FilterBox label="级别">
          <select aria-label="级别" value={severity} onChange={event => update({ severity: event.target.value, page: '' })} className="bg-transparent outline-none">
            <option value="" className="bg-panel">全部</option>
            {severities.map(value => <option key={value} value={value} className="bg-panel">{value}</option>)}
          </select>
        </FilterBox>
      </div>
      <Panel className="overflow-x-auto">
        {incidents.isPending && <EmptyState title="正在载入事件" />}
        {incidents.isError && (
          <EmptyState tone="bad" title="事件读取失败" action={<Button onClick={() => void incidents.refetch()}>重试</Button>}>{incidents.error.message}</EmptyState>
        )}
        {incidents.data?.total === 0 && (
          filtered ? (
            <EmptyState title="这个筛选下没有事件" action={<Button onClick={() => update({ status: 'all', severity: '', page: '' })}>查看全部事件</Button>}>
              换一个状态或级别试试，或者查看全部事件。
            </EmptyState>
          ) : notConfigured ? (
            <EmptyState title="还没有任何事件">告警接入尚未配置，Alertmanager 的告警进不来；按上方提示配置后，事件才会出现在这里。</EmptyState>
          ) : (
            <EmptyState title="还没有任何事件">Alertmanager 把告警发到平台后，归并成的事件会出现在这里。</EmptyState>
          )
        )}
        {incidents.data && incidents.data.total > 0 && (
          <>
            <table className="w-full min-w-[640px] border-collapse text-left text-[13px] leading-5">
              <thead className="text-xs text-dim">
                <tr><th className={th}>级别</th><th className={th}>事件</th><th className={th}>状态</th><th className={th}>持续</th><th className={th}>负责人</th></tr>
              </thead>
              <tbody>
                {incidents.data.items.map(incident => (
                  <tr key={incident.id} className="relative border-t border-panel-2 hover:bg-panel-2/40">
                    <td className={td}><SeverityBadge severity={incident.severity} /></td>
                    <td className={td}>
                      <Link to={`/incidents/${incident.id}`} className="font-medium text-fg after:absolute after:inset-0">{incident.title}</Link>
                      <span className="block text-xs text-muted">{[`#${incident.id}`, incident.service, `告警 ${incident.alert_count} 条`].filter(Boolean).join(' · ')}</span>
                    </td>
                    <td className={td}><IncidentStatusPill status={incident.status} /></td>
                    <td className={`${td} tabular-nums`}>{formatDuration(incidentDuration(incident))}</td>
                    <td className={`${td} ${assigneeName(incident) ? '' : 'text-muted'}`}>{assigneeName(incident) || '未认领'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            <Pagination page={page} pageSize={pageSize} total={incidents.data.total} onPage={value => update({ page: String(value) })} />
          </>
        )}
      </Panel>
    </Page>
  );
}
