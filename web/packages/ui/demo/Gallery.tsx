import { useEffect, useRef, useState } from 'react';
import {
  ArrowUpRight, BookOpen, Braces, ChevronRight, ClipboardCheck, CodeXml, Eye, Layers, LayoutDashboard, ListTree,
  Menu, Moon, MousePointerClick, Palette, PanelTop, Search, Sun, Table2, Tags, TextCursorInput,
  ToggleLeft, X,
} from 'lucide-react';
import { Badge, Button, DataState, IconButton, Input, PicusMark, PicusProvider, Segmented } from '../src/index';
import { Code } from './Code';
import { Events, sample, type Incident } from './Events';
import { HistoryExample } from './HistoryExample';
import historySource from './HistoryExample.tsx?raw';
import { ChecksExample } from './ChecksExample';
import checksSource from './ChecksExample.tsx?raw';
import { DetailExample } from './DetailExample';
import detailSource from './DetailExample.tsx?raw';
import { EvidenceExample } from './EvidenceExample';
import evidenceSource from './EvidenceExample.tsx?raw';
import { version } from '../package.json';
import { IncidentDetail } from './IncidentDetail';
import source from './Events.tsx?raw';
import styles from './events.css?raw';
import { Actions, Choices, Fields, Feedback, Labels, Tables, Tokens } from './Examples';

const pages = [
  { id: 'events', group: '场景示例', name: '事件工作台', icon: LayoutDashboard, keywords: '事件工作台 incidents' },
  { id: 'review', group: '场景示例', name: '事件复核', icon: ClipboardCheck, keywords: '详情 时间线 复核' },
  { id: 'evidence', group: '场景示例', name: '故障组与证据', icon: Layers, keywords: 'GroupSummary EvidencePanel ComparisonTable PropagationGraph 传播路径 对比 FactList FilterBar MissingValue TimeLabel StatusLabel 证据 缺失 筛选 时间', example: Evidence },
  { id: 'history', group: '场景示例', name: '趋势与实例变化', icon: Table2, keywords: 'TrendLine CountFilter DetailTable StateTimeline 趋势 时间线 实例 筛选 多维表格', example: History },
  { id: 'checks', group: '场景示例', name: '实例详情与采集核查', icon: ListTree, keywords: 'CheckList DetailGrid DetailHeader 状态 缺失 采集 主机 容器', example: Checks },
  { id: 'start', group: '指南', name: '快速接入', icon: BookOpen, keywords: '安装 npm PicusProvider PicusMark' },
  { id: 'tokens', group: '指南', name: '主题变量', icon: Palette, keywords: 'tokens density theme 颜色 密度' },
  { id: 'buttons', group: '操作与输入', name: '按钮', icon: MousePointerClick, keywords: 'Button IconButton buttonClass', example: Actions },
  { id: 'fields', group: '操作与输入', name: '输入框与表单', icon: TextCursorInput, keywords: 'Input Textarea Field', example: Fields },
  { id: 'choices', group: '操作与输入', name: '分段选择与开关', icon: ToggleLeft, keywords: 'Segmented Switch', example: Choices },
  { id: 'tables', group: '数据与反馈', name: '表格与分页', icon: Table2, keywords: 'Table TableScroll THead TBody Th Td Tr Pagination', example: Tables },
  { id: 'labels', group: '数据与反馈', name: '徽标与状态点', icon: Tags, keywords: 'Badge StatusDot', example: Labels },
  { id: 'details', group: '数据与反馈', name: '详情与时间线', icon: ListTree, keywords: 'DetailHeader Disclosure Timeline TimelineItem SeriesLegend 折叠 图例', example: Details },
  { id: 'feedback', group: '数据与反馈', name: '数据状态与提示', icon: PanelTop, keywords: 'DataState Notice Skeleton 骨架屏 加载 错误', example: Feedback },
] as const;

function currentPage() {
  return pages.find(page => page.id === location.hash.slice(1)) ?? pages[0];
}

function History() {
  return (
    <>
      <p>选择实例查看错误率变化。拖动曲线或使用方向键逐点读数，缺少样本处断开。</p>
      <div className="guide-preview guide-details"><HistoryExample /></div>
      <Code file="HistoryExample.tsx" text={`import { PicusProvider } from '@picus/ui';
import '@picus/ui/styles.css';
${historySource.replace("'../src/index'", "'@picus/ui'")}

export default function App() {
  return <PicusProvider density="compact"><HistoryExample /></PicusProvider>;
}`} />
    </>
  );
}

function Checks() {
  return (
    <>
      <p>切换采集场景，查看缺失字段和核查结果。两种场景的重启次数均为零。</p>
      <div className="guide-preview guide-details"><ChecksExample /></div>
      <Code file="ChecksExample.tsx" text={`import { PicusProvider } from '@picus/ui';
import '@picus/ui/styles.css';
${checksSource.replace("'../src/index'", "'@picus/ui'")}

export default function App() {
  return <PicusProvider density="compact"><ChecksExample /></PicusProvider>;
}`} />
    </>
  );
}

function Evidence() {
  return (
    <>
      <p>切换数据源查看触发证据。选中一条路径可突出沿途节点和其他路径的共用节点，再次选择恢复全图。</p>
      <div className="guide-preview guide-details"><EvidenceExample /></div>
      <Code file="EvidenceExample.tsx" text={`import { PicusProvider } from '@picus/ui';
import '@picus/ui/styles.css';
${evidenceSource.replace("'../src/index'", "'@picus/ui'")}

export default function App() {
  return <PicusProvider density="compact"><EvidenceExample /></PicusProvider>;
}`} />
    </>
  );
}

function Details() {
  return (
    <>
      <h2>DetailHeader · Disclosure · Timeline · SeriesLegend</h2>
      <div className="guide-preview guide-details"><DetailExample /></div>
      <Code text={`import { PicusProvider } from '@picus/ui';
import '@picus/ui/styles.css';
${detailSource.replace("'../src/index'", "'@picus/ui'")}

export default function App() {
  return <PicusProvider><DetailExample /></PicusProvider>;
}`} />
    </>
  );
}

function Start() {
  return (
    <>
      <h2>安装本地包</h2>
      <p>在 React 19 项目中运行。组件以 ESM 发布，包含 TypeScript 类型声明。</p>
      <Code file="终端" text={`npm install ./picus-ui-${version}.tgz`} />
      <h2>渲染第一个组件</h2>
      <p>在入口引入一次样式，将使用组件的区域放在 PicusProvider 内。</p>
      <Code file="App.tsx" text={`import { useState } from 'react';
import { Button, PicusMark, PicusProvider } from '@picus/ui';
import '@picus/ui/styles.css';

export default function App() {
  const [dark, setDark] = useState(false);

  return (
    <PicusProvider theme={dark ? 'dark' : 'light'} density="comfortable">
      <Button onClick={() => setDark(!dark)}>
        <PicusMark size={18} />
        {dark ? '切换到亮色' : '切换到暗色'}
      </Button>
    </PicusProvider>
  );
}`} />
    </>
  );
}

function Showcase({ onReview }: { onReview: (incident: Incident) => void }) {
  const [code, setCode] = useState(false);
  return (
    <>
      <div className="guide-title">
        <h1>事件工作台</h1><Badge>示例数据</Badge>
        <Button size="sm" aria-expanded={code} onClick={() => setCode(!code)}>
          {code ? <Eye size={15} /> : <CodeXml size={15} />}{code ? '返回预览' : '查看代码'}
        </Button>
      </div>
      <div hidden={code}><Events onReview={onReview} /></div>
      {code ? <>
        <p>按<a href="#start">快速接入</a>引入基础样式，在 PicusProvider 内渲染 &lt;Events /&gt;。以下两个文件放在同一目录。</p>
        <Code file="Events.tsx" text={source.replace("'../src/index'", "'@picus/ui'")} />
        <Code file="events.css" text={styles} />
      </> : <div className="guide-related">
        <span>相关组件</span>
        {pages.filter(item => ['evidence', 'tables', 'labels', 'choices', 'feedback'].includes(item.id)).map(item => (
          <a key={item.id} href={'#' + item.id}>{item.name}<ArrowUpRight size={14} /></a>
        ))}
      </div>}
    </>
  );
}

export function Gallery() {
  const [page, setPage] = useState(currentPage);
  const [incident, setIncident] = useState(sample[0]);
  const [theme, setTheme] = useState<'light' | 'dark'>('dark');
  const [density, setDensity] = useState<'comfortable' | 'compact'>('compact');
  const [query, setQuery] = useState('');
  const [open, setOpen] = useState(false);
  const search = useRef<HTMLInputElement>(null);
  const menu = useRef<HTMLButtonElement>(null);
  const main = useRef<HTMLElement>(null);
  const matches = pages.filter(item => [item.name, item.keywords, item.group].join(' ').toLowerCase().includes(query.toLowerCase().trim()));

  useEffect(() => {
    function navigate() {
      setPage(currentPage());
      setOpen(false);
      setQuery('');
      main.current?.focus({ preventScroll: true });
      window.scrollTo(0, 0);
    }
    function keydown(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.ctrlKey || event.metaKey || event.altKey) return;
      if (event.key === 'Escape' && open) {
        setOpen(false);
        menu.current?.focus();
      }
      if (event.key !== '/' || (event.target as HTMLElement).matches('input, textarea, [contenteditable]')) return;
      event.preventDefault();
      if (menu.current?.offsetWidth) setOpen(true);
      requestAnimationFrame(() => search.current?.focus());
    }
    window.addEventListener('hashchange', navigate);
    window.addEventListener('keydown', keydown);
    return () => {
      window.removeEventListener('hashchange', navigate);
      window.removeEventListener('keydown', keydown);
    };
  }, [open]);

  useEffect(() => {
    document.title = page.name + ' · Picus UI';
  }, [page]);

  return (
    <PicusProvider theme={theme} density={density} className="guide">
      <header className="guide-top">
        <IconButton ref={menu} className="guide-menu" label={open ? '收起导航' : '展开导航'}
          aria-controls="guide-sidebar" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? <X size={19} /> : <Menu size={19} />}
        </IconButton>
        <div className="guide-path"><Braces size={17} />组件库 <ChevronRight size={13} /> <span>{page.group}</span></div>
        <a href="#events" onClick={() => setOpen(false)} className="guide-brand guide-mobile"><PicusMark size={26} />Picus UI</a>
        <Segmented label="显示密度" value={density} onChange={setDensity}
          options={[{ value: 'comfortable', label: '舒适' }, { value: 'compact', label: '紧凑' }]} />
        <IconButton size="md" label={theme === 'light' ? '切换到暗色' : '切换到亮色'}
          onClick={() => setTheme(theme === 'light' ? 'dark' : 'light')}>
          {theme === 'light' ? <Moon size={18} /> : <Sun size={18} />}
        </IconButton>
      </header>
      <aside id="guide-sidebar" className="guide-sidebar" data-open={open}>
        <a className="guide-brand" href="#events"><PicusMark size={32} />Picus UI <span>{version}</span></a>
        <div className="guide-search">
          <Search size={15} />
          <Input ref={search} type="search" aria-label="搜索组件" aria-keyshortcuts="/" placeholder="搜索组件"
            value={query} onChange={event => setQuery(event.target.value)}
            onKeyDown={event => {
              if (event.nativeEvent.isComposing) return;
              if (event.key === 'Escape' && query) {
                event.preventDefault();
                setQuery('');
              }
              if (event.key === 'Enter' && matches[0]) {
                location.hash = matches[0].id;
                setQuery('');
                setOpen(false);
                main.current?.focus();
              }
            }} />
          {!query && <kbd>/</kbd>}
        </div>
        <nav aria-label="组件导航">
          {matches.map(({ name, group, id, icon: Icon }, index) => (
            <div key={id}>
              {matches[index - 1]?.group !== group && <h2>{group}</h2>}
              <a href={'#' + id} aria-current={page.id === id ? 'page' : undefined}
                onClick={event => {
                  if (event.ctrlKey || event.metaKey || event.shiftKey) return;
                  setOpen(false);
                  setQuery('');
                  if (id === page.id) main.current?.focus();
                }}>
                <Icon size={16} />{name}
              </a>
            </div>
          ))}
          {!matches.length && <DataState state="empty" title="未找到组件" action={
            <Button size="sm" variant="ghost" onClick={() => { setQuery(''); search.current?.focus(); }}>清空搜索</Button>
          } />}
        </nav>
      </aside>
      <main className="guide-main" ref={main} tabIndex={-1}>
        <div className="guide-page" hidden={page.id !== 'events'}>
          <Showcase onReview={item => { setIncident(item); location.hash = 'review'; }} />
        </div>
        {page.id === 'review' && (
          <IncidentDetail incident={incident} onBack={() => { location.hash = 'events'; }} />
        )}
        {page.id !== 'events' && page.id !== 'review' && (
          <div className="guide-page guide-doc" key={page.id}>
            <h1>{page.name}</h1>
            {page.id === 'start' ? <Start /> : page.id === 'tokens' ? <Tokens /> : <page.example />}
          </div>
        )}
      </main>
    </PicusProvider>
  );
}
