import { MoreHorizontal, Settings } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { formatPercent } from '../lib/format';
import {
  Badge, BlockError, Button, buttonClass, CopyButton, Count, Dialog, DialogClose, DialogContent, DialogFooter, DialogTrigger, Donut, DropdownMenu, DropdownMenuContent,
  DropdownMenuItem, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger, EmptyState, Expand, Field,
  FilterBox, FilterSelect, Gauge, IconButton, Input, Labels, LegendItem, Meter, Monogram, Page, PageHeader, Pagination, Panel, Popover, PopoverContent,
  PopoverTrigger, SearchBox, Segmented, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, SkeletonRows, Spinner, StackBar, StaleStrip, StatusDot,
  StatusPill, Switch, Table, TBody, Td, Th, THead, Tabs, TabsContent, TabsList, TabsTrigger, toast, ToggleChips, Tooltip, Tr, WarningBanner, type ChartSegment,
  type Tone,
} from '.';
import { CatalogDemo } from './catalog/Demo';

const tones: Tone[] = ['ok', 'warn', 'bad', 'info', 'accent', 'neutral'];
const variants = ['primary', 'secondary', 'ghost', 'success', 'danger'] as const;
const chartSegments: ChartSegment[] = [
  { value: 18, tone: 'ok', label: '正常' },
  { value: 4, tone: 'warn', label: '告警' },
  { value: 2, tone: 'bad', label: '故障' },
  { value: 3, tone: 'neutral', label: '未知' },
];

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Panel title={title}>
      <div className="flex flex-wrap items-start gap-x-6 gap-y-4 p-4">{children}</div>
    </Panel>
  );
}

/** Dev-only showcase of every shared part in its states. `?open=select|dialog|menu|popover|tooltip` opens one layer on load (for screenshots). */
export function Gallery() {
  const open = new URLSearchParams(window.location.search).get('open');
  const [page, setPage] = useState(2);
  const [radio, setRadio] = useState('1h');
  const [on, setOn] = useState(true);
  const [search, setSearch] = useState('');
  const [statusFilter, setStatusFilter] = useState('');
  const [viewMode, setViewMode] = useState<'cards' | 'table' | 'timeline'>('cards');
  const [chipValues, setChipValues] = useState<string[]>(['ok']);
  const [chipSingle, setChipSingle] = useState<string[]>(['all']);
  const [expanded, setExpanded] = useState(false);

  return (
    <Page>
      <PageHeader title="组件陈列" description="控制台组件与交互状态" actions={
        <a className={buttonClass({ variant: 'primary' })} href="/packages/ui/demo/">打开独立组件库</a>
      } />

      <Section title="Button">
        {variants.map(variant => <Button key={variant} variant={variant}>{variant}</Button>)}
        {variants.map(variant => <Button key={`d-${variant}`} variant={variant} disabled>{variant} 禁用</Button>)}
        {variants.map(variant => <Button key={`s-${variant}`} variant={variant} size="sm">{variant} sm</Button>)}
      </Section>

      <Section title="Input / Field">
        <div className="w-64"><Field label="名称" hint="用于在列表里识别它">{control => <Input {...control} placeholder="例如 生产环境告警群" />}</Field></div>
        <div className="w-64"><Field label="地址" error="地址必须以 https:// 开头">{control => <Input {...control} defaultValue="ftp://x" />}</Field></div>
        <div className="w-64"><Field label="令牌">{control => <Input {...control} disabled defaultValue="已设置" />}</Field></div>
      </Section>

      <Section title="SearchBox / FilterSelect / CopyButton">
        <SearchBox value={search} onChange={setSearch} label="搜索" placeholder="搜索名称、地址或标签" className="w-60" />
        <FilterSelect
          label="状态"
          value={statusFilter}
          onChange={setStatusFilter}
          options={[
            { value: '', label: '全部' },
            { value: 'ok', label: '正常' },
            { value: 'warn', label: '警告' },
            { value: 'bad', label: '异常' },
          ]}
        />
        <CopyButton text="kubectl get pods -A" label="复制命令" />
        <CopyButton text="https://picus.example/mcp" label="复制地址" actionText="复制地址" variant="primary" />
        <CopyButton text="trace-9f31a" label="仅图标复制" showText={false} />
        <CopyButton text="trace-9f31a" label="紧凑图标复制" showText={false} size="xs" />
      </Section>

      <Section title="Segmented / ToggleChips">
        <Segmented
          label="视图模式"
          value={viewMode}
          onChange={setViewMode}
          options={[
            { value: 'cards', label: '卡片' },
            { value: 'table', label: '表格' },
            { value: 'timeline', label: '时间线' },
          ]}
        />
        <ToggleChips
          aria-label="状态筛选（md）"
          value={chipValues}
          onChange={setChipValues}
          options={[
            { value: 'ok', label: '正常' },
            { value: 'warn', label: '警告' },
            { value: 'bad', label: '异常' },
          ]}
        />
        <ToggleChips
          aria-label="单选芯片（sm）"
          single
          size="sm"
          value={chipSingle}
          onChange={setChipSingle}
          options={[
            { value: 'all', label: '全部' },
            { value: 'active', label: '进行中' },
            { value: 'ended', label: '已结束' },
          ]}
        />
      </Section>

      <Section title="Select">
        <div className="w-56">
          <Field label="级别">
            {control => (
              <Select defaultValue="p2" defaultOpen={open === 'select'}>
                <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="p1">P1 紧急</SelectItem>
                  <SelectItem value="p2">P2 重要</SelectItem>
                  <SelectItem value="p3">P3 一般</SelectItem>
                  <SelectItem value="p4" disabled>P4 提示（不可选）</SelectItem>
                </SelectContent>
              </Select>
            )}
          </Field>
        </div>
        <div className="w-56">
          <Field label="未选择时">
            {control => (
              <Select>
                <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                <SelectContent><SelectItem value="a">选项 A</SelectItem></SelectContent>
              </Select>
            )}
          </Field>
        </div>
        <div className="w-56">
          <Field label="错误" error="必须选一项">
            {control => (
              <Select>
                <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                <SelectContent><SelectItem value="a">选项 A</SelectItem></SelectContent>
              </Select>
            )}
          </Field>
        </div>
      </Section>

      <Section title="Dialog / DropdownMenu / Popover / Tooltip / Switch / Expand">
        <Dialog defaultOpen={open === 'dialog'}>
          <DialogTrigger asChild><Button>打开弹窗</Button></DialogTrigger>
          <DialogContent title="删除「内核参数调优.md」？" description="删除后检索不到这篇文档，原文件也一并删除，不能恢复。" size="sm">
            <DialogFooter>
              <DialogClose asChild><Button>取消</Button></DialogClose>
              <DialogClose asChild><Button variant="danger">确认删除</Button></DialogClose>
            </DialogFooter>
          </DialogContent>
        </Dialog>

        <DropdownMenu defaultOpen={open === 'menu'}>
          <DropdownMenuTrigger asChild><Button><MoreHorizontal size={16} aria-hidden />更多</Button></DropdownMenuTrigger>
          <DropdownMenuContent align="start">
            <DropdownMenuLabel>时间范围</DropdownMenuLabel>
            <DropdownMenuRadioGroup value={radio} onValueChange={setRadio}>
              <DropdownMenuRadioItem value="15m">最近 15 分钟</DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="1h">最近 1 小时</DropdownMenuRadioItem>
              <DropdownMenuRadioItem value="24h">最近 24 小时</DropdownMenuRadioItem>
            </DropdownMenuRadioGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem>重命名</DropdownMenuItem>
            <DropdownMenuItem disabled>导出（不可用）</DropdownMenuItem>
            <DropdownMenuItem tone="danger">删除</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>

        <Popover defaultOpen={open === 'popover'}>
          <PopoverTrigger asChild><Button>筛选</Button></PopoverTrigger>
          <PopoverContent>
            <div className="flex flex-col gap-3">
              <Field label="关键字">{control => <Input {...control} placeholder="名称、IP" />}</Field>
              <div className="flex justify-end"><Button size="sm" variant="primary">应用</Button></div>
            </div>
          </PopoverContent>
        </Popover>

        <IconButton label="设置"><Settings size={16} aria-hidden /></IconButton>
        <Tooltip content="自定义悬停提示" side="bottom">
          <Button size="sm">悬停提示</Button>
        </Tooltip>
        {open === 'tooltip' && <span className="text-xs text-dim">（悬停图标按钮看提示）</span>}

        <label className="flex items-center gap-2 text-[13px]">
          <Switch checked={on} onCheckedChange={setOn} />
          启用渠道
        </label>
        <label className="flex items-center gap-2 text-[13px]"><Switch disabled />已停用</label>
        <label className="flex items-center gap-2 text-[13px]"><Switch disabled defaultChecked />锁定开启</label>

        <div className="flex basis-full flex-col gap-2">
          <Button size="sm" aria-expanded={expanded} onClick={() => setExpanded(value => !value)} className="w-fit">
            {expanded ? '收起折叠区域' : '展开折叠区域'}
          </Button>
          <Expand open={expanded}>
            <div className="rounded-lg border border-line bg-bg px-3 py-2.5 text-[13px] text-muted">
              使用 <code className="font-mono text-xs text-code-fg">grid-template-rows</code> 展开与收起的详情内容。
            </div>
          </Expand>
        </div>
      </Section>

      <Section title="知识目录编辑（catalog）">
        <CatalogDemo />
      </Section>

      <Section title="Tabs">
        <Tabs defaultValue="hosts" className="w-full">
          <TabsList>
            <TabsTrigger value="hosts">主机<span className="font-normal tabular-nums text-muted">12</span></TabsTrigger>
            <TabsTrigger value="network">网络设备<span className="font-normal tabular-nums text-muted">3</span></TabsTrigger>
            <TabsTrigger value="k8s" disabled>集群</TabsTrigger>
          </TabsList>
          <TabsContent value="hosts"><p className="text-[13px] text-muted">主机页签的内容。</p></TabsContent>
          <TabsContent value="network"><p className="text-[13px] text-muted">网络设备页签的内容。</p></TabsContent>
        </Tabs>
      </Section>

      <Section title="Count / MiniCharts">
        <div className="flex items-center gap-2">
          <span className="text-2xl font-semibold"><Count value={page * 137} /></span>
          <Button size="sm" onClick={() => setPage(value => value + 1)}>换一个数</Button>
        </div>
        <div className="flex items-center gap-4">
          <Donut segments={chartSegments} center={27} />
          <div className="flex flex-col gap-1">
            {chartSegments.map(segment => <LegendItem key={segment.label} segment={segment} />)}
          </div>
        </div>
        <Gauge ratio={0.78} tone="accent" label="索引完成度" />
        <div className="flex max-w-full flex-col gap-2">
          <StackBar segments={chartSegments} />
          <div className="flex flex-wrap items-center gap-3">
            <Meter label="CPU" value={42} />
            <Meter label="内存" value={84} />
            <Meter label="磁盘" value={94} />
            <Meter label="I/O" value={null} />
          </div>
        </div>
      </Section>

      <Section title="Labels">
        <div className="w-72"><Labels labels={{ alertname: 'HighErrorRate', service: 'checkout-web', instance: 'checkout-web-7c9d5b8f6d-x2kqp.prod.svc.cluster.local:8080' }} /></div>
      </Section>

      <Section title="Badge / StatusPill / StatusDot / FilterBox">
        {tones.map(tone => <Badge key={tone} tone={tone}>{tone}</Badge>)}
        <StatusPill tone="ok">在线</StatusPill>
        <div className="flex items-center gap-2.5">
          {tones.map(tone => <StatusDot key={`xs-${tone}`} tone={tone} size="xs" />)}
          {tones.map(tone => <StatusDot key={`sm-${tone}`} tone={tone} size="sm" />)}
          <StatusDot tone="ok" pulse label="进行中" />
          <StatusDot tone="accent" pulse />
        </div>
        <FilterBox label="时间"><span>最近 1 小时</span></FilterBox>
        <IconButton label="设置（sm）"><Settings size={15} aria-hidden /></IconButton>
        <IconButton label="设置（md）" size="md"><Settings size={15} aria-hidden /></IconButton>
        <IconButton label="删除" tone="danger"><Settings size={15} aria-hidden /></IconButton>
        <Spinner />
        <Monogram name="Picus" /><Monogram name="admin" round /><Monogram name="Ollama" size="lg" />
      </Section>

      <Section title="SkeletonRows / BlockError / StaleStrip">
        <div className="w-full max-w-md rounded-[10px] border border-line bg-panel"><SkeletonRows rows={3} /></div>
        <div className="flex w-full max-w-md flex-col gap-3">
          <div className="rounded-[10px] border border-line bg-panel">
            <BlockError message="指标数据源连接超时" onRetry={() => toast({ title: '正在重试' })} />
          </div>
          <StaleStrip onRetry={() => toast({ title: '正在刷新' })} />
        </div>
      </Section>

      <Panel title="Table + Pagination" actions={<Button size="sm">导出</Button>}>
        <div className="overflow-x-auto">
          <Table aria-label="示例">
            <THead>
              <Tr>
                <Th>名称</Th>
                <Th>状态</Th>
                <Th className="text-right">CPU</Th>
                <Th>最后上报</Th>
                <Th className="w-10"><span className="sr-only">操作</span></Th>
              </Tr>
            </THead>
            <TBody>
              {[
                ['web-01', 'ok', '在线', formatPercent(23, 'percent'), '5 秒前'],
                ['db-02', 'warn', '负载高', formatPercent(91, 'percent'), '12 秒前'],
                ['edge-07', 'bad', '离线', '无数据', '3 小时前'],
              ].map(([name, tone, label, cpu, seen], index) => (
                <Tr key={name} selected={index === 1} onClick={() => undefined}>
                  <Td className="font-mono font-medium">{name}</Td>
                  <Td><StatusPill tone={tone as Tone}>{label}</StatusPill></Td>
                  <Td className="text-right">{cpu}</Td>
                  <Td className="text-muted">{seen}</Td>
                  <Td className="text-right"><IconButton label="更多"><MoreHorizontal size={14} aria-hidden /></IconButton></Td>
                </Tr>
              ))}
            </TBody>
          </Table>
        </div>
        <Pagination page={page} pageSize={20} total={1234} onPage={setPage} jump />
      </Panel>

      <Section title="Pagination 边界">
        <div className="w-full rounded-lg border border-line"><Pagination page={1} pageSize={20} total={0} onPage={() => undefined} /></div>
        <div className="w-full rounded-lg border border-line"><Pagination page={1} pageSize={20} total={7} onPage={() => undefined} /></div>
      </Section>

      <Section title="EmptyState / WarningBanner / Toast">
        <div className="w-72 rounded-lg border border-line bg-panel"><EmptyState title="还没有接入任何机器" action={<Button>接入新机器</Button>}>在目标机器上安装 Edge 后，它会出现在这里。</EmptyState></div>
        <div className="w-72 rounded-lg border border-line bg-panel"><EmptyState tone="bad" title="设备列表读取失败" action={<Button>重试</Button>}>无法连接到服务端。</EmptyState></div>
        <div className="w-80"><WarningBanner title="仍在使用初始密码">请尽快修改 admin 的密码。</WarningBanner></div>
        <div className="flex flex-wrap gap-2">
          <Button onClick={() => toast({ title: '已保存', tone: 'ok' })}>成功</Button>
          <Button onClick={() => toast({ title: '保存失败', description: '服务端返回 500，请稍后重试。', tone: 'bad' })}>失败</Button>
          <Button onClick={() => toast({ title: '即将过期', description: '令牌将在 3 天后过期。', tone: 'warn' })}>警告</Button>
          <Button onClick={() => toast({ title: '已复制到剪贴板', tone: 'info' })}>信息</Button>
          <Button onClick={() => toast({ title: '后台任务已开始' })}>普通</Button>
        </div>
      </Section>
    </Page>
  );
}
