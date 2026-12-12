import { useState } from 'react';
import { Badge, CheckList, DetailGrid, DetailHeader, Segmented, StatusLabel, TimeLabel } from '../src/index';

export function ChecksExample() {
  const [mode, setMode] = useState<'current' | 'partial'>('partial');
  const partial = mode === 'partial';
  return (
    <>
      <DetailHeader headingLevel={2} title="orders-worker-03" status={<Badge>示例数据</Badge>}
        metadata="生产环境 · 华东" actions={
          <Segmented label="采集场景" value={mode} onChange={setMode} options={[
            { value: 'current', label: '完整采集' }, { value: 'partial', label: '部分采集' },
          ]} />
        } />
      <DetailGrid aria-label="实例信息" missing="未上报" fields={[
        { label: '运行时', value: 'containerd' },
        { label: '重启次数', value: 0, note: '最近 24 小时' },
        { label: '镜像', value: 'registry.example.com/orders/worker:1.8.4', fullWidth: true },
        { label: '端口', value: partial ? null : '8080/tcp' },
        { label: '最后采样', value: <TimeLabel dateTime="14:32">14:32 UTC+8</TimeLabel> },
      ]} />
      <CheckList aria-label="采集核查" items={[
        { key: 'cpu', label: 'CPU 使用率', status: <StatusLabel tone="ok">已采集</StatusLabel>, detail: '最近一次采样为 12.4%' },
        { key: 'ports', label: '端口映射', status: <StatusLabel tone={partial ? 'warn' : 'ok'}>{partial ? '缺少数据' : '已采集'}</StatusLabel>,
          detail: partial ? '运行时未提供端口信息，无法判断是否对外发布。' : '主机端口 8080 映射到容器端口 8080。' },
      ]} />
    </>
  );
}
