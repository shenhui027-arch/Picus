import type { LucideIcon } from 'lucide-react';
import {
  Activity,
  BarChart2,
  Bell,
  BookOpen,
  Bot,
  Boxes,
  CheckCircle2,
  ClipboardCheck,
  Coins,
  Compass,
  Cpu,
  HardDrive,
  Home,
  Layers,
  Network,
  Plug,
  Server,
  Settings,
  ShieldCheck,
  Sparkles,
  Terminal,
  Workflow,
} from 'lucide-react';

export type NavGroupKey = 'assistant' | 'observe' | 'assets' | 'automation';

export interface NavItem {
  key: string;
  path: string;
  labelKey: string;
  icon: LucideIcon;
  exact?: boolean;
  operatorOnly?: boolean;
  adminOnly?: boolean;
  group?: NavGroupKey;
  children?: NavItem[];
  /** Additional URL prefixes whose active page should highlight this item. */
  matchPrefixes?: string[];
  /** Keep the route searchable/resolvable in nav data while hiding it from the sidebar list. */
  sidebarHidden?: boolean;
  milestone?: string;
}

export const primaryNavItems: NavItem[] = [
  { key: 'home', path: '/', labelKey: 'nav.home', icon: Home, exact: true },
  {
    key: 'incidents',
    path: '/incidents',
    labelKey: 'nav.incidents',
    icon: Bell,
    matchPrefixes: ['/alert-rules'],
  },
  { key: 'reports', path: '/reports', labelKey: 'nav.reports', icon: BarChart2 },
  { key: 'usage', path: '/usage', labelKey: 'nav.usage', icon: Coins },
  {
    key: 'assistant',
    path: '/assistant',
    labelKey: 'nav.assistant',
    icon: Bot,
    group: 'assistant',
  },
  {
    key: 'observe',
    path: '/observe',
    labelKey: 'nav.observe',
    icon: Activity,
    group: 'observe',
    children: [
      { key: 'topology', path: '/topology', labelKey: 'nav.topology', icon: Network, group: 'observe' },
      { key: 'services', path: '/services', labelKey: 'nav.services', icon: Cpu, group: 'observe' },
      {
        key: 'explore',
        path: '/explore',
        labelKey: 'nav.explore',
        icon: Compass,
        group: 'observe',
        matchPrefixes: ['/metrics', '/logs', '/traces'],
      },
    ],
  },
  {
    key: 'assets',
    path: '/assets',
    labelKey: 'nav.assets',
    icon: Server,
    group: 'assets',
    matchPrefixes: ['/devices', '/kube'],
    children: [
      { key: 'devices', path: '/devices', labelKey: 'nav.devices', icon: HardDrive, group: 'assets', sidebarHidden: true },
      { key: 'kube', path: '/kube', labelKey: 'nav.kube', icon: Boxes, group: 'assets', sidebarHidden: true },
      { key: 'security', path: '/security', labelKey: 'nav.security', icon: ShieldCheck, group: 'assets' },
      { key: 'terminal', path: '/terminal', labelKey: 'nav.terminal', icon: Terminal, operatorOnly: true, group: 'assets' },
    ],
  },
  {
    key: 'automation',
    path: '/automation',
    labelKey: 'nav.automation',
    icon: Workflow,
    group: 'automation',
    children: [
      { key: 'workflows', path: '/workflows', labelKey: 'nav.workflows', icon: Workflow, group: 'automation' },
      { key: 'inspections', path: '/inspections', labelKey: 'nav.inspections', icon: ClipboardCheck, group: 'automation' },
      { key: 'approvals', path: '/approvals', labelKey: 'nav.approvals', icon: CheckCircle2, group: 'automation' },
      { key: 'skills', path: '/skills', labelKey: 'nav.skills', icon: Sparkles, group: 'automation' },
      { key: 'changeSkills', path: '/change-skills', labelKey: 'nav.changeSkills', icon: Layers, operatorOnly: true, group: 'automation', matchPrefixes: ['/changes'] },
      { key: 'mcp', path: '/mcp', labelKey: 'nav.mcp', icon: Plug, adminOnly: true, group: 'automation' },
    ],
  },
  {
    key: 'knowledge',
    path: '/knowledge',
    labelKey: 'nav.knowledge',
    icon: BookOpen,
    matchPrefixes: ['/docs'],
  },
];

export const settingsNavItem: NavItem = {
  key: 'settings',
  path: '/settings',
  labelKey: 'nav.settings',
  icon: Settings,
};

export const flatNavItems: NavItem[] = [
  ...primaryNavItems.flatMap(item => (item.children ? item.children : [item])),
  settingsNavItem,
];

export const allNavItems: NavItem[] = [
  ...primaryNavItems.flatMap(item => (item.children ? [item, ...item.children] : [item])),
  settingsNavItem,
];

const byKey = new Map(allNavItems.map(item => [item.key, item]));

export function navItemByKey(key: string): NavItem | undefined {
  return byKey.get(key);
}

export function canAccessItem(item: Pick<NavItem, 'operatorOnly' | 'adminOnly'>, role?: string): boolean {
  if (item.adminOnly) return role === 'admin';
  if (item.operatorOnly) return role !== undefined && role !== 'viewer';
  return true;
}

const restrictedItems = allNavItems.filter(item => item.adminOnly || item.operatorOnly);

export function canVisitPath(path: string, role?: string): boolean {
  for (const item of restrictedItems) {
    if (path === item.path || path.startsWith(`${item.path}/`) || path === `${item.path}/*`) {
      if (!canAccessItem(item, role)) return false;
    }
  }
  return true;
}

export function matchesNavPath(item: Pick<NavItem, 'path' | 'exact' | 'matchPrefixes'>, pathname: string): boolean {
  if (item.exact) return pathname === item.path;
  if (pathname === item.path || pathname.startsWith(`${item.path}/`)) return true;
  return item.matchPrefixes?.some(prefix => pathname === prefix || pathname.startsWith(`${prefix}/`)) ?? false;
}

export function groupOfPath(pathname: string): NavGroupKey | null {
  for (const item of primaryNavItems) {
    if (!item.group) continue;
    if (matchesNavPath(item, pathname)) return item.group;
    if (item.children?.some(child => matchesNavPath(child, pathname))) return item.group;
  }
  return null;
}
