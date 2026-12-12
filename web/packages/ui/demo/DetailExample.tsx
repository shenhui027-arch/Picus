import { useState } from 'react';
import {
  Badge, Button, DetailHeader, Disclosure, SeriesLegend, Timeline, TimelineItem,
} from '../src/index';

const series = [
  { value: 'median', label: 'P50', color: 'var(--picus-info)' },
  { value: 'tail', label: 'P99', color: 'var(--picus-accent-fg)' },
] as const;

export function DetailExample() {
  const [open, setOpen] = useState(true);
  const [only, setOnly] = useState<'median' | 'tail' | null>(null);
  return (
    <>
      <DetailHeader headingLevel={3} title="订单服务" metadata={<Badge tone="ok">运行正常</Badge>}
        actions={<Button onClick={() => setOpen(!open)}>{open ? '收起记录' : '展开记录'}</Button>} />
      <Disclosure title="变更记录" summary="2 条" open={open} onOpenChange={setOpen}>
        <Timeline aria-label="变更记录">
          <TimelineItem time="10:36">健康检查通过</TimelineItem>
          <TimelineItem time="10:32">升级到 2.4.1</TimelineItem>
        </Timeline>
      </Disclosure>
      <SeriesLegend label="响应时间" items={series} value={only} onChange={setOnly} />
      <output>
        {only !== 'tail' && 'P50 24 ms　'}
        {only !== 'median' && 'P99 96 ms'}
      </output>
    </>
  );
}
