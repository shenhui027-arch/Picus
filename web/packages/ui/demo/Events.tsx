import { useRef, useState } from 'react';
import {
  Badge, Button, DataState, FilterBar, Input, Pagination, Segmented, StatusLabel,
  Table, TableScroll, TBody, Td, Th, THead, TimeLabel, Tr,
} from '../src/index';
import './events.css';

const phases = ['待处理', '处理中', '已恢复'] as const;
const colors = ['warn', 'info', 'ok'] as const;
const actions = ['开始处理', '标为已恢复', '重新打开'];
const filters = [
  { value: 'all', label: '全部' },
  { value: 'active', label: '未恢复' },
  { value: 'closed', label: '已恢复' },
] as const;

export type Incident = {
  id: number;
  level: 1 | 2 | 3;
  title: string;
  service: string;
  time: string;
  phase: 0 | 1 | 2;
  metric: string;
  unit: string;
  threshold: number;
  values: number[];
};

// 示例数据。每分钟一个采样点，最后一点是触发值。
export const sample: Incident[] = [
  { id: 1042, level: 1, title: '支付接口响应超时', service: 'payment-api', time: '14:32', phase: 0, metric: 'P99 延迟', unit: 'ms', threshold: 500,
    values: [78, 90, 83, 121, 93, 109, 185, 163, 208, 354, 267, 303, 285, 492, 438, 632, 691, 620, 758, 820] },
  { id: 1041, level: 2, title: '主库连接池接近上限', service: 'orders-db', time: '14:26', phase: 1, metric: '连接池使用率', unit: '%', threshold: 90,
    values: [62, 66, 68, 78, 76, 72, 80, 83, 79, 81, 86, 91, 94] },
  { id: 1040, level: 2, title: '消息队列消费积压', service: 'order-worker', time: '14:09', phase: 0, metric: '待消费消息', unit: '条', threshold: 1000,
    values: [148, 282, 348, 209, 510, 604, 732, 930, 1271, 1492] },
  { id: 1039, level: 3, title: '缓存未命中率升高', service: 'catalog-cache', time: '13:58', phase: 2, metric: '未命中率', unit: '%', threshold: 15,
    values: [2, 4, 3, 9, 12, 11, 14, 17, 18] },
  { id: 1038, level: 1, title: '网关错误率突增', service: 'edge-gateway', time: '13:47', phase: 1, metric: '5xx 错误率', unit: '%', threshold: 5,
    values: [0.3, 0.6, 0.5, 1.2, 1, 4, 3.4, 6.7, 8.2] },
  { id: 1037, level: 2, title: '日志盘空间不足', service: 'log-store', time: '13:35', phase: 2, metric: '磁盘使用率', unit: '%', threshold: 85,
    values: [70, 71, 72, 74, 78, 78, 83, 84, 87] },
  { id: 1036, level: 3, title: '定时任务执行缓慢', service: 'report-job', time: '13:17', phase: 2, metric: '执行耗时', unit: 's', threshold: 30,
    values: [10, 12, 9, 13, 18, 12, 22, 35, 41] },
  { id: 1035, level: 2, title: '数据库复制延迟', service: 'orders-db', time: '13:08', phase: 1, metric: '复制延迟', unit: 's', threshold: 5,
    values: [0, 1, 2, 1, 1, 3, 4, 6, 8] },
  { id: 1034, level: 3, title: '容器重启频繁', service: 'sync-agent', time: '12:52', phase: 2, metric: '累计重启', unit: '次', threshold: 3,
    values: [0, 1, 1, 2, 2, 3, 4, 5] },
  { id: 1033, level: 2, title: '节点内存不足', service: 'search-node', time: '12:39', phase: 2, metric: '内存使用率', unit: '%', threshold: 90,
    values: [50, 73, 62, 75, 84, 86, 92, 93] },
];

function Snapshot({ event }: { event: Incident }) {
  const { values, threshold, unit } = event;
  const max = Math.max(...values) * 1.1;
  const y = (value: number) => 86 - 86 * value / max;
  const points = values.map((value, i) => [260 * i / (values.length - 1), y(value)].join(',')).join(' ');
  return (
    <figure>
      <figcaption>{event.metric}<strong>{values.at(-1)} <small>{unit}</small></strong></figcaption>
      <svg viewBox="0 0 260 86" role="img" aria-label={`触发时${event.metric} ${values.at(-1)} ${unit}，阈值 ${threshold} ${unit}`}>
        <polygon points={`0,86 ${points} 260,86`} fill="currentColor" opacity=".09" />
        <path d={`M0 ${y(threshold)} H260`} stroke="var(--picus-warn)" strokeDasharray="4 4" />
        <polyline points={points} stroke="currentColor" fill="none" strokeWidth="2" strokeLinejoin="round" />
        <circle cx="260" cy={y(values.at(-1)!)} r="3.5" fill="currentColor" />
      </svg>
      <div><span>前 {values.length - 1} 分钟</span><span>触发于 {event.time}</span></div>
    </figure>
  );
}

const pageSize = 6;

export function Events({ onReview }: { onReview?: (incident: Incident) => void }) {
  const [events, setEvents] = useState(sample);
  const [filter, setFilter] = useState<typeof filters[number]['value']>('all');
  const [query, setQuery] = useState('');
  const [sort, setSort] = useState<{ key: 'time' | 'level'; order: 'ascending' | 'descending' }>({ key: 'time', order: 'descending' });
  const [page, setPage] = useState(1);
  const [selected, setSelected] = useState<number>();
  const detail = useRef<HTMLElement>(null);
  const list = useRef<HTMLDivElement>(null);

  const results = events.filter(event => {
    const text = `${event.title} ${event.service} INC-${event.id}`.toLowerCase();
    return (filter === 'all' || (filter === 'closed') === (event.phase === 2)) && text.includes(query.trim().toLowerCase());
  }).sort((a, b) => {
    const order = sort.key === 'time' ? a.time.localeCompare(b.time) : a.level - b.level;
    return sort.order === 'ascending' ? order : -order;
  });
  const pages = Math.max(1, Math.ceil(results.length / pageSize));
  const current = Math.min(page, pages);
  const rows = results.slice((current - 1) * pageSize, current * pageSize);
  const active = rows.find(row => row.id === selected) ?? rows[0];

  function changePage(next: number) {
    setSelected(undefined);
    setPage(next);
  }

  function changePhase() {
    setEvents(events.map(event => event.id === active.id
      ? { ...event, phase: event.phase === 0 ? 1 : event.phase === 1 ? 2 : 0 }
      : event));
    if (filter !== 'all' && active.phase !== 0) {
      changePage(rows.length === 1 ? Math.max(1, current - 1) : current);
      list.current?.focus();
    }
  }

  return (
    <div className="incident-demo">
      <div className="incident-layout">
        <div className="incident-list" ref={list} tabIndex={-1}>
          <FilterBar label="筛选事件" className="incident-tools">
            <Segmented label="事件状态" options={filters} value={filter}
              onChange={value => { setFilter(value); changePage(1); }} />
            <Input type="search" aria-label="搜索事件或服务" placeholder="搜索事件或服务" value={query}
              onChange={event => { setQuery(event.target.value); changePage(1); }} />
          </FilterBar>
          {active ? <>
            <TableScroll aria-label="示例事件列表">
              <Table aria-label="运维事件">
                <THead>
                  <Tr>
                    <Th sort={sort.key === 'level' ? sort.order : 'none'}
                      onSort={order => { setSort({ key: 'level', order }); changePage(1); }}>级别</Th>
                    <Th className="incident-number">编号</Th>
                    <Th>事件</Th>
                    <Th className="incident-time" align="right" sort={sort.key === 'time' ? sort.order : 'none'}
                      onSort={order => { setSort({ key: 'time', order }); changePage(1); }}>触发时间</Th>
                    <Th align="right">状态</Th>
                  </Tr>
                </THead>
                <TBody>
                  {rows.map(event => (
                    <Tr key={event.id} selected={event.id === active.id} onClick={() => {
                      setSelected(event.id);
                      if (detail.current && list.current && detail.current.offsetTop > list.current.offsetTop) {
                        detail.current.focus();
                        detail.current.scrollIntoView({ block: 'nearest' });
                      }
                    }}>
                      <Td><Badge tone={event.level === 1 ? 'bad' : event.level === 2 ? 'warn' : 'neutral'}>P{event.level}</Badge></Td>
                      <Td className="incident-number"><code>INC-{event.id}</code></Td>
                      <Td>
                        {onReview
                          ? <button className="incident-name" onClick={() => onReview(event)}>{event.title}</button>
                          : <span className="incident-name">{event.title}</span>}
                        <code>{event.service}</code>
                      </Td>
                      <Td className="incident-time" align="right"><TimeLabel dateTime={event.time}>{event.time}</TimeLabel></Td>
                      <Td align="right"><StatusLabel tone={colors[event.phase]}>{phases[event.phase]}</StatusLabel></Td>
                    </Tr>
                  ))}
                </TBody>
              </Table>
            </TableScroll>
            <Pagination aria-label="事件分页" page={current} pageCount={pages} onPageChange={changePage}
              previousLabel="上一页" nextLabel="下一页">共 {results.length} 条</Pagination>
          </> : (
            <DataState state="empty" title="没有匹配的事件" action={
              <Button onClick={() => { setQuery(''); setFilter('all'); changePage(1); }}>清空筛选</Button>
            } />
          )}
        </div>
        {active && <aside ref={detail} aria-label="事件详情" tabIndex={-1} className="incident-detail">
          <div key={active.id} aria-live="polite">
            <div className="incident-id"><code>INC-{active.id}</code><Badge tone={colors[active.phase]}>{phases[active.phase]}</Badge></div>
            <h2>{active.title}</h2>
            <code>{active.service}</code>
            <Snapshot event={active} />
            <div className="incident-limit">告警阈值 <span>&gt; {active.threshold} {active.unit}</span></div>
          </div>
          <div className="incident-actions">
            {onReview && <Button onClick={() => onReview(active)}>事件复核</Button>}
            <Button className="incident-back" onClick={() => list.current?.focus()}>返回列表</Button>
            <Button variant="primary" onClick={changePhase}>{actions[active.phase]}</Button>
          </div>
        </aside>}
      </div>
    </div>
  );
}
