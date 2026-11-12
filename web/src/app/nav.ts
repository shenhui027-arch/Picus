import {
  Activity, BellRing, BookOpen, Boxes, CalendarCheck, FileSearch, GitBranch, Home, LineChart, ListTree, Network, Plug,
  ScrollText, Settings, ShieldCheck, Sparkles, Wrench, type LucideIcon,
} from 'lucide-react';

export interface NavItem {
  path: string;
  label: string;
  icon: LucideIcon;
  /** The milestone that builds this page; absent once the page exists. */
  milestone?: string;
  /** What the page will let the user do, shown until it is built. */
  summary?: string;
}

export interface NavGroup {
  label?: string;
  items: NavItem[];
}

/** The console's navigation, in the order of the prototype (docs/原型). */
export const navGroups: NavGroup[] = [
  { items: [{ path: '/', label: '首页', icon: Home }] },
  {
    label: '可观测',
    items: [
      { path: '/services', label: '服务监控', icon: Activity, milestone: 'M3', summary: '每个服务的请求量、错误率、延迟，以及它依赖的东西是否正常。' },
      { path: '/metrics', label: '指标', icon: LineChart, milestone: 'M3', summary: '全部设备的 CPU、内存、磁盘和网络指标。' },
      { path: '/logs', label: '日志', icon: ScrollText, milestone: 'M3', summary: '按服务、主机和关键词查日志。' },
      { path: '/traces', label: '调用链', icon: ListTree, milestone: 'M3', summary: '一次请求经过了哪些服务，时间花在哪一段。' },
      { path: '/incidents', label: '告警与事件', icon: BellRing, milestone: 'M5', summary: '告警归并成事件，AI 自动调查并给出根因候选。' },
    ],
  },
  {
    label: '资源',
    items: [
      { path: '/devices', label: '全部设备', icon: Boxes, milestone: 'M2', summary: '装了 Edge 的机器和它发现的一切。' },
      { path: '/topology', label: '拓扑', icon: Network, milestone: 'M4', summary: '应用、服务、中间件、设备和网络之间的关系，网络连接自动识别。' },
    ],
  },
  {
    label: '智能体',
    items: [
      { path: '/assistant', label: 'AI 助手', icon: Sparkles, milestone: 'M6', summary: '用对话的方式调查问题。' },
      { path: '/workflows', label: '工作流', icon: GitBranch, milestone: 'M8', summary: '把触发、调查、审批和通知编排成固定流程。' },
      { path: '/skills', label: '技能', icon: Wrench, milestone: 'M6', summary: '把一类问题的排查方法打包，智能体按需加载。' },
      { path: '/mcp', label: 'MCP', icon: Plug, milestone: 'M6', summary: '用 MCP 协议接入外部系统的工具。' },
    ],
  },
  {
    label: '知识',
    items: [
      { path: '/knowledge', label: '知识库', icon: BookOpen, milestone: 'M7', summary: 'Runbook、SOP、历史案例和代码仓库。' },
      { path: '/docs', label: '文档检索', icon: FileSearch, milestone: 'M7', summary: '提前导入的文档，没有外网也能按关键词查到。' },
    ],
  },
  {
    label: '日常',
    items: [
      { path: '/tasks', label: '巡检任务', icon: CalendarCheck, milestone: 'M8', summary: '定时让 AI 把该看的都看一遍，生成报告。' },
      { path: '/approvals', label: '审批', icon: ShieldCheck, milestone: 'M8', summary: '任何会改动生产环境的操作，都要由人批准后才执行。' },
    ],
  },
];

export const settingsItem: NavItem = { path: '/settings', label: '设置', icon: Settings, milestone: 'M2', summary: '模型、数据源、Edge 代理、通知渠道、用户与权限。' };

export const allNavItems: NavItem[] = [...navGroups.flatMap(group => group.items), settingsItem];
