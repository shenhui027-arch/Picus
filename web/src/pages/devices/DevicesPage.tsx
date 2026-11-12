import { Search } from 'lucide-react';
import { useMemo, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router';
import { useMe, useSystemInfo } from '../../lib/session';
import { Button, EmptyState, Page, PageHeader } from '../../ui';
import { useDevices, type Device } from './api';
import { DeviceDetail } from './DeviceDetail';
import { formatAge, formatTime } from './format';
import { currentMetrics, DeviceStatus } from './status';

function matches(device: Device, query: string): boolean {
  const addresses = (device.facts.interfaces ?? []).flatMap(item => item.addrs ?? []);
  const haystack = [device.name, device.primary_ip, ...addresses, device.facts.platform, device.facts.platform_version, device.facts.os].join('\n').toLowerCase();
  return haystack.includes(query.toLowerCase());
}

function Percent({ value }: { value: number | null | undefined }) {
  if (value === undefined || value === null) return <span className="text-dim">无数据</span>;
  return <span className={value >= 90 ? 'font-semibold text-warn' : ''}>{Math.round(value)}%</span>;
}

/** The host list with its detail panel; the selected device lives in the URL as ?id=. */
export function DevicesPage() {
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const me = useMe();
  const info = useSystemInfo();
  const devices = useDevices();
  const [query, setQuery] = useState('');
  const [onlyAbnormal, setOnlyAbnormal] = useState(false);
  const isAdmin = me.data?.role === 'admin';
  const timezone = info.data?.site.timezone;
  const selectedId = Number(params.get('id'));

  const items = useMemo(() => devices.data?.items ?? [], [devices.data]);
  const abnormal = items.filter(device => device.health !== 'ok').length;
  const filtered = useMemo(() => {
    const text = query.trim();
    return items.filter(device => (!onlyAbnormal || device.health !== 'ok') && (text === '' || matches(device, text)));
  }, [items, query, onlyAbnormal]);
  const selected = items.find(device => device.id === selectedId);

  const select = (id: number | null) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (id === null) next.delete('id');
      else next.set('id', String(id));
      return next;
    }, { replace: true });
  };
  const enroll = () => navigate('/settings/edge');
  const clearFilters = () => { setQuery(''); setOnlyAbnormal(false); };

  return (
    <Page>
      <PageHeader
        title="全部设备"
        description="装了 Edge 的机器和它发现的一切，都在这里"
        actions={isAdmin && <Button variant="primary" onClick={enroll}>接入新机器</Button>}
      />

      <nav aria-label="设备类型" className="flex gap-1 border-b border-line">
        <Link to="/devices" aria-current="page" className="inline-flex min-h-[34px] items-center gap-1.5 border-b-2 border-accent-fg px-3 font-semibold text-fg">
          主机<span className="font-normal tabular-nums text-muted">{devices.data?.total ?? ''}</span>
        </Link>
      </nav>

      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <label className="flex min-h-[34px] flex-[0_1_300px] items-center gap-2 rounded-lg border border-line-strong bg-panel px-3">
          <Search size={16} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
          <span className="sr-only">搜索主机</span>
          <input type="text" value={query} onChange={event => setQuery(event.target.value)} placeholder="搜索名称、IP、操作系统" className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim" />
        </label>
        <button
          type="button"
          aria-pressed={onlyAbnormal}
          onClick={() => setOnlyAbnormal(value => !value)}
          className={`min-h-[34px] rounded-lg border px-3 text-[13px] ${onlyAbnormal ? 'border-accent-fg bg-accent-soft font-semibold text-accent-fg' : 'border-line-strong bg-panel font-medium text-fg hover:bg-panel-2'}`}
        >
          只看异常 · {abnormal}
        </button>
        {devices.data && <span className="ml-auto text-[13px] text-muted">显示 {filtered.length} 台，共 {devices.data.total} 台</span>}
      </div>

      {devices.isPending && <EmptyState title="正在读取设备列表" />}
      {devices.isError && !devices.data && (
        <EmptyState tone="bad" title="设备列表读取失败" action={<Button onClick={() => void devices.refetch()}>重试</Button>}>{devices.error.message}</EmptyState>
      )}
      {devices.data && items.length === 0 && (
        <EmptyState
          title="还没有接入任何机器"
          action={isAdmin ? <Button onClick={enroll}>接入新机器</Button> : undefined}
        >
          {isAdmin ? '在目标机器上安装 Edge 后，它会出现在这里。' : '在目标机器上安装 Edge 后，它会出现在这里。请联系管理员接入。'}
        </EmptyState>
      )}
      {devices.data && items.length > 0 && (
        <div className="flex flex-wrap items-start gap-4">
          <section aria-label="主机列表" className="min-w-0 flex-[999_1_520px] overflow-x-auto rounded-lg border border-line bg-panel">
            {filtered.length === 0 ? (
              <EmptyState title="没有符合条件的机器" action={<Button onClick={clearFilters}>清除筛选</Button>} />
            ) : (
              <table aria-label="主机" className="w-full min-w-[560px] border-collapse text-[13px] leading-5">
                <thead>
                  <tr className="text-left text-xs text-muted">
                    <th scope="col" className="px-4 py-2.5 font-medium">名称</th>
                    <th scope="col" className="px-2 py-2.5 font-medium">状态</th>
                    <th scope="col" className="px-2 py-2.5 text-right font-medium">CPU</th>
                    <th scope="col" className="px-2 py-2.5 text-right font-medium">内存</th>
                    <th scope="col" className="px-2 py-2.5 text-right font-medium">磁盘</th>
                    <th scope="col" className="px-4 py-2.5 font-medium">最后上报</th>
                  </tr>
                </thead>
                <tbody className="tabular-nums">
                  {filtered.map(device => {
                    const metrics = currentMetrics(device);
                    const isSelected = device.id === selected?.id;
                    const platform = [device.facts.platform, device.facts.platform_version].filter(Boolean).join(' ');
                    const sub = [device.primary_ip, platform].filter(Boolean).join(' · ');
                    return (
                      <tr key={device.id} onClick={() => select(device.id)} className={`cursor-pointer border-t border-panel-2 ${isSelected ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2'}`}>
                        <td className="px-4 py-2.5">
                          <button type="button" aria-current={isSelected ? 'true' : undefined} onClick={event => { event.stopPropagation(); select(device.id); }} className="block text-left font-mono font-medium text-fg">{device.name}</button>
                          {sub && <span className="text-xs text-muted">{sub}</span>}
                        </td>
                        <td className="px-2 py-2.5"><DeviceStatus device={device} /></td>
                        <td className="px-2 py-2.5 text-right"><Percent value={metrics?.cpu_percent} /></td>
                        <td className="px-2 py-2.5 text-right"><Percent value={metrics?.memory_percent} /></td>
                        <td className="px-2 py-2.5 text-right"><Percent value={metrics?.disk_percent} /></td>
                        <td className="px-4 py-2.5 text-muted">
                          {device.last_seen_at ? <span title={formatTime(device.last_seen_at, timezone)}>{formatAge(device.last_seen_at, devices.data.now)}</span> : '从未上报'}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}
          </section>
          {selected && (
            <DeviceDetail device={selected} now={devices.data.now} timezone={timezone} isAdmin={isAdmin} onRemoved={() => select(null)} />
          )}
        </div>
      )}
    </Page>
  );
}
