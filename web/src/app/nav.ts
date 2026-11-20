import {
  Activity, BellPlus, BellRing, BookOpen, Boxes, CalendarCheck, FileSearch, GitBranch, Home, LineChart, ListTree, MessagesSquare, Network, Plug,
  ScrollText, Settings, ShieldAlert, ShieldCheck, ShipWheel, SquareTerminal, Wrench, type LucideIcon,
} from 'lucide-react';

export interface NavItem {
  path: string;
  /** Names the entry in the `common` namespace: `nav.items.<key>.label`, and `.summary` for pages not built yet. */
  key: string;
  icon: LucideIcon;
  /** The milestone that builds this page; absent once the page exists. */
  milestone?: string;
  /** Hidden from read-only accounts, who cannot do anything there. */
  operatorOnly?: boolean;
}

/**
 * The console's sections as one flat list, in the order an on-call engineer reaches for them: the
 * daily view, alerts, the assistant and the map first, then the telemetry behind them; then the
 * machines and clusters to act on; then the routine checks and rules; then knowledge and the
 * assistant's extensions. Settings sits apart at the bottom.
 */
export const navItems: NavItem[] = [
  { path: '/', key: 'home', icon: Home },
  { path: '/incidents', key: 'incidents', icon: BellRing, milestone: 'M5' },
  { path: '/assistant', key: 'assistant', icon: MessagesSquare, milestone: 'M6' },
  { path: '/topology', key: 'topology', icon: Network, milestone: 'M4' },
  { path: '/services', key: 'services', icon: Activity, milestone: 'M3' },
  { path: '/traces', key: 'traces', icon: ListTree, milestone: 'M3' },
  { path: '/logs', key: 'logs', icon: ScrollText, milestone: 'M3' },
  { path: '/metrics', key: 'metrics', icon: LineChart, milestone: 'M3' },
  { path: '/devices', key: 'devices', icon: Boxes },
  { path: '/kube', key: 'kube', icon: ShipWheel },
  { path: '/terminal', key: 'terminal', icon: SquareTerminal, operatorOnly: true },
  { path: '/inspections', key: 'tasks', icon: CalendarCheck, milestone: 'M8' },
  { path: '/security', key: 'security', icon: ShieldAlert },
  { path: '/approvals', key: 'approvals', icon: ShieldCheck, milestone: 'M8' },
  { path: '/alert-rules', key: 'alertRules', icon: BellPlus },
  { path: '/knowledge', key: 'knowledge', icon: BookOpen, milestone: 'M7' },
  { path: '/docs', key: 'docs', icon: FileSearch, milestone: 'M7' },
  { path: '/workflows', key: 'workflows', icon: GitBranch, milestone: 'M8' },
  { path: '/skills', key: 'skills', icon: Wrench, milestone: 'M6' },
  { path: '/mcp', key: 'mcp', icon: Plug, milestone: 'M6' },
];

export const settingsItem: NavItem = { path: '/settings', key: 'settings', icon: Settings, milestone: 'M2' };

export const allNavItems: NavItem[] = [...navItems, settingsItem];
