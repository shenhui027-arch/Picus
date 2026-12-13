import { useState } from 'react';
import { Badge, Button, CountFilter, DetailTable, FilterBar, StateTimeline, TrendLine, type StateChange, type TrendPoint } from '../src/index';

const rows = [
  { name: 'gateway-02', requests: 1260, errors: 0.04, points: [[0, 0], [1, 1], [2, null], [3, 8], [4, 6], [5, 4]] },
  { name: 'gateway-01', requests: 884, errors: 0, points: [[0, 0], [1, 0], [2, 0], [3, 0], [4, 0], [5, 0]] },
  { name: 'worker-01', requests: 0, errors: null, points: [] },
] satisfies { name: string; requests: number; errors: number | null; points: TrendPoint[] }[];

const changes: Record<string, StateChange[]> = {
  'gateway-02': [
    { key: '3', time: '14:03', status: '错误率升高', tone: 'warn', detail: '8%' },
    { key: '2', time: '14:02', status: '缺少样本' },
    { key: '1', time: '14:01', status: '错误率升高', tone: 'warn', detail: '1%' },
    { key: '0', time: '14:00', status: '错误率低于 1%', tone: 'ok' },
  ],
  'gateway-01': [{ key: '0', time: '14:00', status: '错误率低于 1%', tone: 'ok' }],
};

export function HistoryExample() {
  const [filter, setFilter] = useState('all');
  const [selected, setSelected] = useState(rows[0]);
  const [descending, setDescending] = useState(true);
  const shown = rows.filter(row => filter === 'all' || row.errors === null)
    .sort((a, b) => (a.requests - b.requests) * (descending ? -1 : 1));
  const active = shown.includes(selected) ? selected : shown[0];
  return (
    <>
      <FilterBar label="筛选实例" actions={<Badge>示例数据</Badge>}>
        <CountFilter label="采集情况" value={filter} onChange={setFilter} options={[
          { value: 'all', label: '全部', count: rows.length },
          { value: 'missing', label: '缺少错误率', count: 1 },
        ]} />
      </FilterBar>
      <DetailTable label="实例" rows={shown} rowKey={row => row.name} missing="—" columns={[
        { key: 'name', label: '实例', render: row => <Button size="sm" variant={active === row ? 'primary' : 'secondary'} aria-pressed={active === row} onClick={() => setSelected(row)}>{row.name}</Button> },
        { key: 'count', label: '请求数', align: 'right', render: row => row.requests,
          sort: descending ? 'descending' : 'ascending', onSort: value => setDescending(value === 'descending') },
        { key: 'errors', label: '错误率', align: 'right', render: row => row.errors === null ? null : `${row.errors * 100}%` },
      ]} />
      <TrendLine key={active.name} label={`${active.name} · 错误率`} points={active.points} range={[0, 5]} step={1}
        formatTime={minute => `14:0${minute}`} formatValue={value => `${value}%`}
        missing="没有错误率样本" gapLabel="部分时段缺少样本" />
      <StateTimeline label="错误率变化" items={changes[active.name] ?? []} />
    </>
  );
}
