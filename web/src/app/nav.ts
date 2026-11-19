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

export interface NavGroup {
  /** Names the heading in the `common` namespace: `nav.groups.<key>`. A group without a key has no heading. */
  key?: string;
  items: NavItem[];
}

/** The console's navigation, in the order of the prototype (docs/原型). */
export const navGroups: NavGroup[] = [
  { items: [{ path: '/', key: 'home', icon: Home }] },
  {
    key: 'observability',
    items: [
      { path: '/services', key: 'services', icon: Activity, milestone: 'M3' },
      { path: '/metrics', key: 'metrics', icon: LineChart, milestone: 'M3' },
      { path: '/logs', key: 'logs', icon: ScrollText, milestone: 'M3' },
      { path: '/traces', key: 'traces', icon: ListTree, milestone: 'M3' },
      { path: '/alert-rules', key: 'alertRules', icon: BellPlus },
      { path: '/incidents', key: 'incidents', icon: BellRing, milestone: 'M5' },
    ],
  },
  {
    key: 'resources',
    items: [
      { path: '/devices', key: 'devices', icon: Boxes },
      { path: '/kube', key: 'kube', icon: ShipWheel },
      { path: '/terminal', key: 'terminal', icon: SquareTerminal, operatorOnly: true },
      { path: '/topology', key: 'topology', icon: Network, milestone: 'M4' },
    ],
  },
  {
    key: 'agents',
    items: [
      { path: '/assistant', key: 'assistant', icon: MessagesSquare, milestone: 'M6' },
      { path: '/workflows', key: 'workflows', icon: GitBranch, milestone: 'M8' },
      { path: '/skills', key: 'skills', icon: Wrench, milestone: 'M6' },
      { path: '/mcp', key: 'mcp', icon: Plug, milestone: 'M6' },
    ],
  },
  {
    key: 'knowledge',
    items: [
      { path: '/knowledge', key: 'knowledge', icon: BookOpen, milestone: 'M7' },
      { path: '/docs', key: 'docs', icon: FileSearch, milestone: 'M7' },
    ],
  },
  {
    key: 'daily',
    items: [
      { path: '/inspections', key: 'tasks', icon: CalendarCheck, milestone: 'M8' },
      { path: '/security', key: 'security', icon: ShieldAlert },
      { path: '/approvals', key: 'approvals', icon: ShieldCheck, milestone: 'M8' },
    ],
  },
];

export const settingsItem: NavItem = { path: '/settings', key: 'settings', icon: Settings, milestone: 'M2' };

export const allNavItems: NavItem[] = [...navGroups.flatMap(group => group.items), settingsItem];
