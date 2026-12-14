import { useRef, useState } from 'react';
import {
  Badge, Button, ComparisonTable, DataState, Disclosure, EvidencePanel, FactList, FilterBar, GroupSummary, MissingValue, PropagationGraph,
  Segmented, StatusLabel, Table, TableScroll, TBody, Td, Th, THead, TimeLabel, Tr,
} from '../src/index';

const sources = [
  { value: 'metrics', label: '指标' },
  { value: 'logs', label: '日志' },
  { value: 'traces', label: '追踪' },
] as const;

export function EvidenceExample() {
  const [source, setSource] = useState<typeof sources[number]['value']>('metrics');
  const filters = useRef<HTMLDivElement>(null);
  return (
    <GroupSummary title="支付接口响应超时" severity={<Badge tone="bad">P1</Badge>} count="3 起事件"
      status={<StatusLabel tone="warn">处理中</StatusLabel>}
      metadata={<><FactList layout="inline" facts={[
        { label: '服务', value: <code>payment-api</code> },
        { label: '开始', value: <TimeLabel dateTime="14:26">14:26</TimeLabel> },
      ]} /><Badge>示例数据</Badge></>}>
      <Disclosure title="关联事件" summary="另有 2 起">
        <TableScroll aria-label="关联事件">
          <Table density="compact">
            <THead><Tr><Th>事件</Th><Th align="right">触发时间</Th><Th align="right">状态</Th></Tr></THead>
            <TBody>
              <Tr><Td>主库连接池接近上限</Td><Td align="right"><TimeLabel dateTime="14:26">14:26</TimeLabel></Td>
                <Td align="right"><StatusLabel tone="warn">处理中</StatusLabel></Td></Tr>
              <Tr><Td>网关错误率突增</Td><Td align="right"><TimeLabel dateTime="14:31">14:31</TimeLabel></Td>
                <Td align="right"><StatusLabel tone="ok">已恢复</StatusLabel></Td></Tr>
            </TBody>
          </Table>
        </TableScroll>
      </Disclosure>
      <EvidencePanel title="触发证据" headingLevel={2} style={{ padding: 0 }}
        metadata={<FilterBar label="筛选证据" ref={filters}>
          <Segmented label="数据源" options={sources} value={source} onChange={setSource} />
        </FilterBar>}
        facts={[
          { label: '触发时间', value: <TimeLabel dateTime="14:32">14:32 UTC+8</TimeLabel> },
          { label: '服务实例', value: <code>payment-api-7b9b4f48c6-qfx7n</code> },
        ]}>
        {source === 'traces' ? (
          <DataState state="missing" title="未采集到调用链" action={
            <Button size="sm" onClick={() => {
              setSource('logs');
              requestAnimationFrame(() => filters.current?.querySelector<HTMLButtonElement>('[aria-checked="true"]')?.focus());
            }}>查看日志</Button>
          } />
        ) : source === 'logs' ? (
          <code>WARN upstream_request_timeout route=/api/payments/checkout upstream=payments-primary.service.cluster.local elapsed_ms=820</code>
        ) : (
          <ComparisonTable aria-label="支付接口延迟" metric="指标" before="触发前 5 分钟" after="触发后 5 分钟" change="变化"
            missing={<MissingValue label="未采集" />} rows={[
              { key: 'p95', label: 'P95 延迟', before: '91 ms', after: '820 ms', change: '+729 ms' },
              { key: 'errors', label: '错误率', before: '0%', after: '3.1%', change: '+3.1 个百分点' },
              { key: 'requests', label: '请求数', before: null, after: 1260 },
            ]} />
        )}
      </EvidencePanel>
      <PropagationGraph aria-label="传播路径" pageSize={2} previousLabel="上一页" nextLabel="下一页" pathLabel={n => `路径 ${n}`} sharedLabel={n => `${n} 条路径共用`}
        paths={[
          { key: 'db', nodes: [
            { key: 'primary', label: <a href="#checks">支付主库</a> },
            { key: 'payment', label: 'payment-api' },
            { key: 'gateway', label: <a href="#history">网关</a> },
          ] },
          { key: 'checkout', nodes: [
            { key: 'primary', label: <a href="#checks">支付主库</a> },
            { key: 'payment', label: 'payment-api' },
            { key: 'orders', label: <a href="#review">结算服务</a> },
          ] },
          { key: 'ledger', nodes: [
            { key: 'primary', label: <a href="#checks">支付主库</a> },
            { key: 'ledger-api', label: 'ledger-api' },
            { key: 'billing', label: '对账服务' },
          ] },
        ]} />
    </GroupSummary>
  );
}
