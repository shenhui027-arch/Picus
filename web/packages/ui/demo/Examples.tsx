import { useState } from 'react';
import { Bell, BellOff } from 'lucide-react';
import {
  Badge, Button, DataState, Field, IconButton, Input, Notice, Pagination, Segmented, Skeleton, SkeletonRows,
  StatusDot, Switch, Table, TableScroll, TBody, Td, Textarea, Th, THead, Tr, type Tone,
} from '../src/index';
import { Code } from './Code';

function Usage({ components, children, managed }: { components: string; children: string; managed?: boolean }) {
  const body = managed ? children : `function Example() {
  return (
    ${children.replaceAll('\n', '\n    ')}
  );
}`;
  return <Code text={`${managed ? "import { useState } from 'react';\n" : ''}import { PicusProvider, ${components} } from '@picus/ui';
import '@picus/ui/styles.css';

${body}

export default function App() {
  return <PicusProvider><Example /></PicusProvider>;
}`} />;
}

export function Actions() {
  const [size, setSize] = useState<'sm' | 'md' | 'lg'>('md');
  const [busy, setBusy] = useState(false);
  const [enabled, setEnabled] = useState(true);
  const [pressed, setPressed] = useState('');
  const variants = [
    ['primary', '保存'], ['secondary', '取消'], ['ghost', '查看'], ['success', '批准'], ['danger', '删除'],
  ] as const;
  return (
    <>
      <h2>Button</h2>
      <div className="guide-row">
        <Segmented label="按钮尺寸" value={size} onChange={setSize} options={[
          { value: 'sm', label: '小' }, { value: 'md', label: '中' }, { value: 'lg', label: '大' },
        ]} />
        <label><Switch checked={busy} onCheckedChange={setBusy} />加载中</label>
      </div>
      <div className="guide-preview">
        <div className="guide-row">
          {variants.map(([variant, label]) => (
            <Button key={variant} variant={variant} size={size} loading={busy} onClick={() => setPressed(variant)}>
              {label}
            </Button>
          ))}
          <Button size={size} disabled>禁用</Button>
        </div>
        <output>{pressed ? `已点击 ${pressed}` : '点击按钮查看对应的 variant'}</output>
      </div>
      <h2>IconButton</h2>
      <div className="guide-row">
        <IconButton size={size} label={enabled ? '关闭提醒' : '开启提醒'} onClick={() => setEnabled(!enabled)}>
          {enabled ? <Bell size={17} /> : <BellOff size={17} />}
        </IconButton>
        <span>{enabled ? '已开启提醒' : '已关闭提醒'}</span>
      </div>
      <Usage components="Button, IconButton">{`<>
  <Button variant="${pressed || 'primary'}" size="${size}"${busy ? ' loading' : ''}>
    ${variants.find(([key]) => key === pressed)?.[1] ?? '保存'}
  </Button>
  <IconButton label="关闭" size="${size}">
    <svg width="16" height="16" aria-hidden="true">
      <path d="M3 3l10 10M13 3L3 13" stroke="currentColor" />
    </svg>
  </IconButton>
</>`}</Usage>
    </>
  );
}

export function Fields() {
  const [name, setName] = useState('api');
  return (
    <>
      <h2>Field · Input · Textarea</h2>
      <div className="guide-form">
        <Field label="服务名称" hint="只读字段">{props => <Input {...props} defaultValue="payment-api" readOnly />}</Field>
        <Field label="规则名称" hint="至少 4 个字符" error={name.trim().length < 4 && '名称过短，至少输入 4 个字符'}>
          {props => <Input {...props} value={name} onChange={event => setName(event.target.value)} />}
        </Field>
        <Field label="备注">{props => <Textarea {...props} rows={3} placeholder="补充触发条件和处置建议" />}</Field>
      </div>
      <Usage managed components="Field, Input, Textarea">{`function Example() {
  const [name, setName] = useState('api');
  return (
    <>
      <Field label="规则名称" error={name.trim().length < 4 && '请至少输入 4 个字符'}>
        {props => <Input {...props} value={name} onChange={e => setName(e.target.value)} />}
      </Field>
      <Field label="备注">{props => <Textarea {...props} rows={3} />}</Field>
    </>
  );
}`}</Usage>
    </>
  );
}

export function Choices() {
  const [enabled, setEnabled] = useState(true);
  const [interval, setPeriod] = useState('5m');
  return (
    <>
      <h2>Switch · Segmented</h2>
      <div className="guide-preview">
        <label><Switch checked={enabled} onCheckedChange={setEnabled} />自动刷新</label>
        <Segmented label="刷新间隔" value={interval} onChange={setPeriod} disabled={!enabled} options={[
          { value: '1m', label: '1 分钟' }, { value: '5m', label: '5 分钟' }, { value: '1h', label: '1 小时' },
        ]} />
        <output>{enabled ? '间隔 ' + interval : '已暂停自动刷新'}</output>
      </div>
      <Usage managed components="Segmented, Switch">{`function Example() {
  const [enabled, setEnabled] = useState(true);
  const [interval, setPeriod] = useState('5m');
  return (
    <>
      <label><Switch checked={enabled} onCheckedChange={setEnabled} />自动刷新</label>
      <Segmented label="刷新间隔" disabled={!enabled} value={interval}
        onChange={setPeriod} options={[
          { value: '1m', label: '1 分钟' },
          { value: '5m', label: '5 分钟' },
          { value: '1h', label: '1 小时' },
        ]} />
    </>
  );
}`}</Usage>
    </>
  );
}

export function Tables() {
  const [page, setPage] = useState(1);
  const [order, setOrder] = useState<'ascending' | 'descending'>('descending');
  const services = [['payment-api', 820], ['orders-db', 154], ['edge-gateway', 97], ['search-node', 62]] as const;
  const sorted = order === 'descending' ? services : [...services].reverse();
  return (
    <>
      <h2>Table · Pagination</h2>
      <div className="guide-table">
        <TableScroll aria-label="服务响应时间示例">
          <Table aria-label="服务延迟">
            <THead><Tr>
              <Th>服务</Th>
              <Th align="right" sort={order} onSort={next => { setOrder(next); setPage(1); }}>P99 延迟</Th>
            </Tr></THead>
            <TBody>
              {sorted.slice(page * 2 - 2, page * 2).map(([name, latency]) => (
                <Tr key={name}><Td>{name}</Td><Td align="right">{latency} ms</Td></Tr>
              ))}
            </TBody>
          </Table>
        </TableScroll>
        <Pagination aria-label="服务分页" previousLabel="上一页" nextLabel="下一页"
          page={page} pageCount={2} onPageChange={setPage}>共 4 条</Pagination>
      </div>
      <Usage managed components="Pagination, Table, TableScroll, TBody, Td, Th, THead, Tr">{`function Example() {
  const [page, setPage] = useState(1);
  const [order, setOrder] = useState<'ascending' | 'descending'>('descending');
  const data = [820, 154, 97, 62];
  if (order === 'ascending') data.reverse();
  return (
    <>
      <TableScroll aria-label="延迟示例">
        <Table aria-label="延迟">
          <THead><Tr><Th sort={order} onSort={setOrder}>P99 延迟</Th></Tr></THead>
          <TBody>
            {data.slice(page * 2 - 2, page * 2).map(ms => (
              <Tr key={ms}><Td>{ms} ms</Td></Tr>
            ))}
          </TBody>
        </Table>
      </TableScroll>
      <Pagination aria-label="分页" previousLabel="上一页" nextLabel="下一页"
        page={page} pageCount={2} onPageChange={setPage} />
    </>
  );
}`}</Usage>
    </>
  );
}

export function Labels() {
  const [pulse, setPulse] = useState(true);
  const names: Record<Tone, string> = {
    ok: '正常', warn: '预警', bad: '故障', info: '处理中', accent: '已选中', neutral: '未启用',
  };
  return (
    <>
      <h2>Badge · StatusDot</h2>
      <label><Switch checked={pulse} onCheckedChange={setPulse} />状态点脉冲</label>
      <Table aria-label="语义色样例" className="guide-tones">
        <THead><Tr><Th>tone</Th><Th align="center">徽标</Th><Th align="center">状态点</Th></Tr></THead>
        <TBody>{Object.entries(names).map(([key, text]) => (
          <Tr key={key}>
            <Td><code>{key}</code></Td>
            <Td align="center"><Badge tone={key as Tone}>{text}</Badge></Td>
            <Td align="center"><StatusDot tone={key as Tone} label={text} pulse={pulse} /></Td>
          </Tr>
        ))}</TBody>
      </Table>
      <Usage components="Badge, StatusDot">{`<PicusProvider style={{ '--picus-badge-min-width': '4.5em' }}>
  <Badge tone="warn">预警</Badge>
  <Badge tone="info">处理中</Badge>
  <StatusDot tone="ok" label="正常"${pulse ? ' pulse' : ''} />
</PicusProvider>`}</Usage>
    </>
  );
}

const states = [
  { value: 'loading', label: '加载', title: '正在读取事件' },
  { value: 'empty', label: '空白', title: '没有匹配的事件' },
  { value: 'error', label: '错误', title: '事件读取失败' },
  { value: 'stale', label: '过期', title: '刷新失败，保留上次结果' },
  { value: 'missing', label: '缺失', title: '此时段没有采样数据' },
] as const;

export function Feedback() {
  const [state, setState] = useState<typeof states[number]['value']>('error');
  const title = states.find(item => item.value === state)!.title;
  return (
    <>
      <h2>DataState</h2>
      <Segmented label="数据状态" value={state} onChange={setState} options={states} />
      <DataState state={state} title={title} />
      <h2>Notice · Skeleton</h2>
      <Notice tone="warn" title="当前为只读模式">更改配置需经审批。</Notice>
      <div className="guide-form" role="status" aria-label="正在加载示例">
        <Skeleton width="52%" height={15} />
        <Skeleton width="88%" height={12} />
      </div>
      <SkeletonRows label="正在加载服务" />
      <Usage components="DataState, Notice, Skeleton, SkeletonRows">{`<>
  <DataState state="${state}" title="${title}" />
  <Notice tone="warn" title="当前为只读模式">更改配置需经审批。</Notice>
  <Skeleton width="52%" height={15} />
  <SkeletonRows label="正在加载服务" />
</>`}</Usage>
    </>
  );
}

export function Tokens() {
  return (
    <>
      <h2>语义色</h2>
      <div className="guide-swatches">
        {['bg', 'panel', 'panel-2', 'line', 'fg', 'muted', 'accent', 'accent-soft', 'ok', 'warn', 'bad', 'info'].map(token => (
          <div key={token}><i style={{ background: `var(--picus-${token})` }} /><code>--picus-{token}</code></div>
        ))}
      </div>
      <h2>主题和密度</h2>
      <p>使用右上角切换全站预览，也可以在局部嵌套 PicusProvider。</p>
      <Usage components="Button">{`<PicusProvider theme="dark" density="compact">
  <Button variant="primary">保存</Button>
</PicusProvider>`}</Usage>
    </>
  );
}
