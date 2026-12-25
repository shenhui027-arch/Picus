import { useQueryClient, type QueryClient } from '@tanstack/react-query';
import { useEffect, useLayoutEffect, useMemo, type ComponentType, type ReactNode } from 'react';
import { matchPath, Navigate, useLocation } from 'react-router';
import i18n from '../i18n';
import { api } from '../lib/api';
import { ServiceRangeEnd } from '../pages/telemetry/serviceRangeEnd';
import { lazyRetry as lazy } from './ErrorBoundary';

const loadHome = () => import('../pages/home/HomePage').then(module => ({ default: module.HomePage }));
const loadIncidents = () => import('../pages/incidents/IncidentsPage').then(module => ({ default: module.IncidentsPage }));
const loadIncidentList = () => import('../pages/incidents/IncidentListPage');
const loadIncidentDetail = () => import('../pages/incidents/IncidentDetailPage');
const loadAlertRules = () => import('../pages/alertrules/AlertRulesPage');
const loadObserveOverview = () => import('../pages/overview/GroupOverviewPage').then(module => ({ default: () => <module.GroupOverviewPage group="observe" /> }));
const loadTopology = () => import('../pages/topology/TopologyPage').then(module => ({ default: module.TopologyPage }));
const loadServices = () => import('../pages/telemetry/ServicesPage').then(module => ({ default: module.ServicesRoutes }));
const loadServiceDetail = () => import('../pages/devices/ServiceDetail');
const loadExplore = () => import('../pages/telemetry/ExplorePage').then(module => ({ default: module.ExplorePage }));
const loadAssetsOverview = () => import('../pages/overview/GroupOverviewPage').then(module => ({ default: () => <module.GroupOverviewPage group="assets" /> }));
const loadDevices = () => import('../pages/devices/DevicesPage').then(module => ({ default: module.DevicesPage }));
const loadHostPage = () => import('../pages/devices/HostPage');
const loadMiddlewareDetail = () => import('../pages/devices/MiddlewareDetail');
const loadKube = () => import('../pages/kube/KubePage').then(module => ({ default: module.KubePage }));
const loadSecurity = () => import('../pages/security/SecurityPage').then(module => ({ default: module.SecurityPage }));
const loadTerminalSessions = () => import('../pages/terminal/SessionsPage').then(module => ({ default: module.SessionsPage }));
const loadTerminalReplay = () => import('../pages/terminal/ReplayPage').then(module => ({ default: module.ReplayPage }));
const loadTerminalWorkspace = () => import('../pages/terminal/workspace/WorkspacePage').then(module => ({ default: module.WorkspacePage }));
const loadAutomationOverview = () => import('../pages/overview/GroupOverviewPage').then(module => ({ default: () => <module.GroupOverviewPage group="automation" /> }));
const loadWorkflows = () => import('../pages/workflows/WorkflowsPage').then(module => ({ default: module.WorkflowsPage }));
const loadInspections = () => import('../pages/inspections/InspectionsPage').then(module => ({ default: module.InspectionsPage }));
const loadApprovals = () => import('../pages/actions/ApprovalsPage').then(module => ({ default: module.ApprovalsPage }));
const loadSkills = () => import('../pages/skills/SkillsPage').then(module => ({ default: module.SkillsPage }));
const loadChangeSkills = () => import('../pages/changeSkills/ChangeSkillsPage').then(module => ({ default: module.ChangeSkillsPage }));
const loadChanges = () => import('../pages/changeSkills/ChangesRoutes').then(module => ({ default: module.ChangesRoutes }));
const loadMcp = () => import('../pages/mcp/McpPage').then(module => ({ default: module.McpPage }));
const loadKnowledge = () => import('../pages/knowledge/KnowledgePage').then(module => ({ default: module.KnowledgePage }));
const loadReports = () => import('../pages/reports/ReportsPage').then(module => ({ default: module.ReportsPage }));
const loadReportsGallery = () => import('../pages/reports/ReportsGalleryPage');
const loadReportDetail = () => import('../pages/reports/ReportDetailPage');
const loadUsage = () => import('../pages/usage/UsagePage').then(module => ({ default: module.UsagePage }));
const loadAssistant = () => import('../pages/assistant/AssistantPage').then(module => ({ default: module.AssistantPage }));
const loadSettings = () => import('../pages/settings/SettingsPage').then(module => ({ default: module.SettingsPage }));

interface RoutePreloadEntry {
  pattern: string;
  namespaces: string[];
  loadChunk?: () => Promise<unknown>;
}

const routePreloads: RoutePreloadEntry[] = [
  {
    pattern: '/incidents/:id',
    namespaces: ['incidents', 'investigate', 'postmortem', 'silences', 'reports', 'assistant', 'toolsets', 'evidence'],
    loadChunk: () => Promise.all([loadIncidents(), loadIncidentDetail()]),
  },
  {
    pattern: '/incidents/*',
    namespaces: ['incidents', 'investigate', 'postmortem'],
    loadChunk: () => Promise.all([loadIncidents(), loadIncidentList()]),
  },
  {
    pattern: '/alert-rules',
    namespaces: ['incidents', 'investigate', 'alertrules', 'telemetry', 'catalog'],
    loadChunk: loadAlertRules,
  },
  {
    pattern: '/devices/hosts/:id',
    namespaces: ['devices', 'silences', 'terminal', 'topology', 'restarts'],
    loadChunk: () => Promise.all([loadDevices(), loadHostPage()]),
  },
  {
    pattern: '/devices/middleware/:id',
    namespaces: ['devices'],
    loadChunk: () => Promise.all([loadDevices(), loadMiddlewareDetail()]),
  },
  { pattern: '/devices/*', namespaces: ['devices'], loadChunk: loadDevices },
  {
    pattern: '/reports/:id/v/:version',
    namespaces: ['reports', 'investigate', 'toolsets', 'incidents'],
    loadChunk: () => Promise.all([loadReports(), loadReportDetail()]),
  },
  {
    pattern: '/reports/:id',
    namespaces: ['reports', 'investigate', 'toolsets', 'incidents'],
    loadChunk: () => Promise.all([loadReports(), loadReportDetail()]),
  },
  {
    pattern: '/reports',
    namespaces: ['reports'],
    loadChunk: () => Promise.all([loadReports(), loadReportsGallery()]),
  },
  {
    pattern: '/reports/*',
    namespaces: ['reports'],
    loadChunk: () => Promise.all([loadReports(), loadReportsGallery()]),
  },
  { pattern: '/usage', namespaces: ['usage'], loadChunk: loadUsage },
  { pattern: '/terminal/sessions/:id', namespaces: ['terminal'], loadChunk: loadTerminalReplay },
  { pattern: '/terminal/w/:id', namespaces: ['terminal', 'terminalWorkspace'], loadChunk: loadTerminalWorkspace },
  { pattern: '/terminal', namespaces: ['terminal'], loadChunk: loadTerminalSessions },
  { pattern: '/', namespaces: ['home', 'incidents', 'investigate', 'telemetry', 'actions', 'workflows'], loadChunk: loadHome },
  { pattern: '/assistant/*', namespaces: ['assistant'], loadChunk: loadAssistant },
  { pattern: '/observe', namespaces: ['home', 'telemetry', 'topology', 'incidents'], loadChunk: loadObserveOverview },
  { pattern: '/topology', namespaces: ['topology', 'topoRules'], loadChunk: loadTopology },
  {
    pattern: '/services/:id',
    namespaces: ['telemetry'],
    loadChunk: () => Promise.all([loadServices(), loadServiceDetail()]),
  },
  { pattern: '/services/*', namespaces: ['telemetry'], loadChunk: loadServices },
  { pattern: '/explore', namespaces: ['telemetry'], loadChunk: loadExplore },
  { pattern: '/metrics', namespaces: ['telemetry'], loadChunk: loadExplore },
  { pattern: '/logs', namespaces: ['telemetry'], loadChunk: loadExplore },
  { pattern: '/traces', namespaces: ['telemetry'], loadChunk: loadExplore },
  {
    pattern: '/assets',
    namespaces: ['home', 'topology', 'security', 'devices', 'hostRulesSecurity', 'hostRulesFault', 'hostRulesAnomaly', 'hostRulesMalware'],
    loadChunk: loadAssetsOverview,
  },
  { pattern: '/kube/*', namespaces: ['kube'], loadChunk: loadKube },
  { pattern: '/security', namespaces: ['security', 'hostRulesSecurity', 'hostRulesFault', 'hostRulesAnomaly', 'hostRulesMalware', 'incidents', 'devices', 'ui'], loadChunk: loadSecurity },
  { pattern: '/automation', namespaces: ['home', 'inspections', 'skills', 'actions', 'workflows'], loadChunk: loadAutomationOverview },
  { pattern: '/workflows/*', namespaces: ['workflows', 'actions', 'reports'], loadChunk: loadWorkflows },
  { pattern: '/inspections', namespaces: ['inspections'], loadChunk: loadInspections },
  { pattern: '/approvals', namespaces: ['actions'], loadChunk: loadApprovals },
  { pattern: '/skills/*', namespaces: ['skills'], loadChunk: loadSkills },
  { pattern: '/change-skills/*', namespaces: ['changeSkills', 'changeRuns'], loadChunk: loadChangeSkills },
  { pattern: '/changes/*', namespaces: ['changeSkills', 'changeRuns'], loadChunk: loadChanges },
  { pattern: '/mcp', namespaces: ['mcp', 'alertrules'], loadChunk: loadMcp },
  { pattern: '/knowledge/*', namespaces: ['knowledge'], loadChunk: loadKnowledge },
  { pattern: '/docs', namespaces: ['knowledge'], loadChunk: loadKnowledge },
  { pattern: '/settings/*', namespaces: ['settings'], loadChunk: loadSettings },
];

const settingsLoaders: Record<string, () => Promise<unknown>> = {
  account: () => import('../pages/account/AccountSection'),
  models: () => import('../pages/llm/ModelsSection'),
  investigation: () => import('../pages/investigate/AutoSection'),
  redaction: () => import('../pages/redaction/RedactionSection'),
  'site-notes': () => import('../pages/investigate/SiteNotesSection'),
  datasources: () => import('../pages/settings/DataSourcesSection'),
  edge: () => import('../pages/devices/EdgeSection'),
  kubernetes: () => import('../pages/kube/ClustersSection'),
  discovery: () => import('../pages/topology/DiscoverySection'),
  users: () => import('../pages/settings/UsersSection'),
  'api-tokens': () => import('../pages/settings/APITokensSection'),
  imbot: () => import('../pages/imbot/BotsSection'),
  audit: () => import('../pages/settings/AuditSection'),
  about: () => import('../pages/settings/AboutSection'),
};

const preloadedRoutes = new Set<string>();
const loadedRoutes = new Set<string>();

function findPreloadEntry(path: string): RoutePreloadEntry | undefined {
  const cleanPath = path.split(/[?#]/)[0] || '/';
  return routePreloads.find(candidate => Boolean(matchPath(candidate.pattern, cleanPath)));
}

/** Whether the target route's JS chunk has finished loading, so a View Transition will not snapshot a fallback. */
export function isRoutePreloaded(path: string): boolean {
  const entry = findPreloadEntry(path);
  return entry !== undefined && loadedRoutes.has(entry.pattern);
}

/** Warm up the JS chunk and base i18n namespaces for a target path on hover/focus. */
export function preloadRoute(path: string) {
  const entry = findPreloadEntry(path);
  if (!entry || preloadedRoutes.has(entry.pattern)) return;
  preloadedRoutes.add(entry.pattern);
  void i18n.loadNamespaces?.(entry.namespaces)?.catch(() => {});
  if (!entry.loadChunk) {
    loadedRoutes.add(entry.pattern);
    return;
  }
  void entry.loadChunk().then(
    () => {
      loadedRoutes.add(entry.pattern);
    },
    () => {
      preloadedRoutes.delete(entry.pattern);
    },
  );
}

/** Warm up an individual settings section chunk ahead of navigation. */
export function preloadSettingsSection(sectionPath: string) {
  const key = sectionPath.replace(/^\/?settings\/?/, '').split(/[/?#]/)[0] || 'account';
  const load = settingsLoaders[key];
  if (!load) return;
  void i18n.loadNamespaces?.('settings')?.catch(() => {});
  void load().catch(() => {});
}

function browserTimezone(): string {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (tz && tz.toLowerCase() !== 'local') return tz;
  } catch {
    // Fallback safely to UTC when Intl timezone lookup is unavailable.
  }
  return 'UTC';
}

/** Prefetch a route's primary queries ahead of navigation; QueryClient's staleTime throttles repeats automatically. */
export function prefetchRouteData(queryClient: QueryClient, path: string) {
  if (typeof document !== 'undefined' && document.hidden) return;
  const [rawPath, rawSearch = ''] = path.split('?');
  const cleanPath = rawPath.split('#')[0] || '/';
  const search = rawSearch.split('#')[0];

  if (cleanPath === '/') {
    void queryClient.prefetchQuery({ queryKey: ['home', 'assets'], queryFn: ({ signal }) => api('/home/assets', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['home', 'incidents'], queryFn: ({ signal }) => api('/home/incidents', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['home', 'changes'], queryFn: ({ signal }) => api('/home/changes', { signal }) });
    return;
  }
  if (cleanPath === '/incidents') {
    const filter = { status: 'firing,acknowledged', severity: '', page: 1 };
    void queryClient.prefetchQuery({
      queryKey: ['incidents', 'groups', filter],
      queryFn: ({ signal }) => api('/incidents/groups?page=1&page_size=20&status=firing%2Cacknowledged', { signal }),
    });
    void queryClient.prefetchQuery({ queryKey: ['incidents', 'ingest'], queryFn: ({ signal }) => api('/incidents/ingest', { signal }) });
    return;
  }
  if (cleanPath === '/reports') {
    const params = { tab: 'all', q: undefined, mine: undefined, from: undefined, page: 1 };
    void queryClient.prefetchQuery({ queryKey: ['pages', 'gallery', params], queryFn: ({ signal }) => api('/pages', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['pages', 'templates', 'all'], queryFn: ({ signal }) => api('/pages/templates', { signal }), staleTime: 5 * 60_000 });
    void queryClient.prefetchQuery({ queryKey: ['pages', 'personal-templates', 'all'], queryFn: ({ signal }) => api('/pages/personal-templates', { signal }), staleTime: 60_000 });
    return;
  }
  if (cleanPath === '/usage') {
    const isAdmin = queryClient.getQueryData<{ role?: string }>(['me'])?.role === 'admin';
    const sp = new URLSearchParams({ days: '14', tz: browserTimezone(), include_system: isAdmin ? 'true' : 'false' }).toString();
    void queryClient.prefetchQuery({ queryKey: ['usage', 'dashboard', sp], queryFn: ({ signal }) => api(`/llm/usage/dashboard?${sp}`, { signal }), staleTime: 30_000 });
    return;
  }
  if (cleanPath === '/topology') {
    void import('../pages/topology/map/api').then(m => queryClient.prefetchQuery(m.topologyMapQuery(null))).catch(() => {});
    return;
  }
  if (cleanPath === '/services') {
    const end = Math.floor(Date.now() / 30_000) * 30;
    void import('../pages/telemetry/servicesApi').then(m => {
      m.preloadServicePage(queryClient, search, end);
    }).catch(() => {});
    return;
  }
  if (cleanPath === '/devices') {
    void queryClient.prefetchQuery({ queryKey: ['devices'], queryFn: ({ signal }) => api('/devices', { signal }) });
    return;
  }
  if (cleanPath === '/security') {
    void queryClient.prefetchQuery({ queryKey: ['host-security', 'overview'], queryFn: ({ signal }) => api('/host-security/overview', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['host-security', 'stats', 14], queryFn: ({ signal }) => api('/host-security/stats?days=14', { signal }), staleTime: 60_000 });
    return;
  }
  if (cleanPath === '/knowledge') {
    void queryClient.prefetchQuery({ queryKey: ['knowledge', 'stats', 30], queryFn: ({ signal }) => api('/knowledge/stats?days=30', { signal }) });
    return;
  }
  if (cleanPath === '/observe') {
    void queryClient.prefetchQuery({ queryKey: ['home', 'assets'], queryFn: ({ signal }) => api('/home/assets', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['home', 'incidents'], queryFn: ({ signal }) => api('/home/incidents', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['system-components'], queryFn: ({ signal }) => api('/system/components', { signal }), staleTime: 10_000 });
    return;
  }
  if (cleanPath === '/assets') {
    void queryClient.prefetchQuery({ queryKey: ['home', 'assets'], queryFn: ({ signal }) => api('/home/assets', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['home', 'changes'], queryFn: ({ signal }) => api('/home/changes', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['system-components'], queryFn: ({ signal }) => api('/system/components', { signal }), staleTime: 10_000 });
    return;
  }
  if (cleanPath === '/automation') {
    void queryClient.prefetchQuery({ queryKey: ['workflows', 'list'], queryFn: ({ signal }) => api('/workflows', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['inspections', 'tasks'], queryFn: ({ signal }) => api('/inspections/tasks', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['actions', 'approvals', 'todo', 1], queryFn: ({ signal }) => api('/approvals?scope=todo&page=1&page_size=20', { signal }) });
    void queryClient.prefetchQuery({ queryKey: ['home', 'changes'], queryFn: ({ signal }) => api('/home/changes', { signal }) });
  }
}

/** Overlap static assets with the session check. A failed import still goes through lazyRetry on navigation. */
export function warmInitialPage() {
  preloadRoute(window.location.pathname);
}

/** Load first-render data and translations alongside the matched page chunk, after the access check. */
export function PagePreload({ children }: { children: ReactNode }) {
  const { pathname, search } = useLocation();
  // Freeze the first window to the same 30s bucket as useTimeRange across chunk loading and second boundaries.
  const end = useMemo(() => matchPath('/services', pathname) ? Math.floor(Date.now() / 30_000) * 30 : undefined, [pathname]);
  const client = useQueryClient();
  // Queue the primary read ahead of background shell queries on connection-limited networks.
  useLayoutEffect(() => {
    let active = true;
    let cleanup: (() => void) | undefined;
    if (matchPath('/topology', pathname)) {
      void import('../pages/topology/map/api').then(m => {
        if (active) void client.prefetchQuery(m.topologyMapQuery(null));
      }).catch(() => {});
    } else if (end !== undefined && !document.hidden) {
      void import('../pages/telemetry/servicesApi').then(m => {
        if (active && !document.hidden) cleanup = m.preloadServicePage(client, search, end);
      }).catch(() => {});
    }
    return () => {
      active = false;
      cleanup?.();
    };
  }, [client, pathname, end]);
  useEffect(() => {
    const entry = findPreloadEntry(pathname);
    if (entry) {
      loadedRoutes.add(entry.pattern);
      preloadedRoutes.add(entry.pattern);
    }
    const incident = matchPath('/incidents/:id', pathname);
    if (pathname === '/') void i18n.loadNamespaces('home');
    else if (matchPath('/devices/hosts/:id', pathname)) void i18n.loadNamespaces(['devices', 'silences', 'terminal', 'topology', 'restarts']);
    else if (matchPath('/devices/*', pathname)) void i18n.loadNamespaces('devices');
    else if (matchPath('/incidents', pathname)) void i18n.loadNamespaces(['incidents', 'investigate', 'postmortem']);
    else if (incident) {
      void i18n.loadNamespaces(['incidents', 'investigate', 'postmortem', 'silences', 'reports', 'assistant', 'toolsets', 'evidence']);
      const id = incident.params.id;
      if (id && /^[1-9]\d*$/.test(id)) {
        void import('../pages/incidents/detailQueries').then(m => {
          void client.prefetchQuery(m.incidentDetailQuery(id));
          void client.prefetchQuery(m.incidentReportsQuery(id));
        }).catch(() => {});
      }
    } else if (matchPath('/reports', pathname)) void i18n.loadNamespaces('reports');
    else if (matchPath('/reports/:id', pathname) || matchPath('/reports/:id/v/:version', pathname)) {
      void i18n.loadNamespaces(['reports', 'investigate', 'toolsets', 'incidents']);
    }
  }, [client, pathname]);
  return <ServiceRangeEnd.Provider value={end}>{children}</ServiceRangeEnd.Provider>;
}

function legacyRedirect(pathname: string, defaults?: Record<string, string>): ComponentType {
  return function LegacyRedirect() {
    const { search, hash } = useLocation();
    const next = new URLSearchParams(search);
    if (defaults) {
      for (const [key, value] of Object.entries(defaults)) {
        if (!next.has(key)) next.set(key, value);
      }
    }
    const qs = next.toString();
    return <Navigate to={{ pathname, search: qs ? `?${qs}` : '', hash }} replace />;
  };
}

/**
 * The pages that exist, by route path. A path may end in "/*" when the page handles sub-routes.
 */
export const pages: Record<string, ComponentType> = {
  '/': lazy(loadHome),
  '/incidents/*': lazy(loadIncidents),
  '/alert-rules': legacyRedirect('/incidents', { view: 'rules' }),
  '/reports/*': lazy(loadReports),
  '/usage': lazy(loadUsage),
  '/assistant/*': lazy(loadAssistant),

  '/observe': lazy(loadObserveOverview),
  '/topology': lazy(loadTopology),
  '/services/*': lazy(loadServices),
  '/explore': lazy(loadExplore),
  '/metrics': legacyRedirect('/explore', { tab: 'metrics' }),
  '/logs': legacyRedirect('/explore', { tab: 'logs' }),
  '/traces': legacyRedirect('/explore', { tab: 'traces' }),

  '/assets': lazy(loadAssetsOverview),
  '/devices/*': lazy(loadDevices),
  '/kube/*': lazy(loadKube),
  '/security': lazy(loadSecurity),
  '/terminal': lazy(loadTerminalSessions),
  '/terminal/sessions/:id': lazy(loadTerminalReplay),
  '/terminal/w/:id': lazy(loadTerminalWorkspace),

  '/automation': lazy(loadAutomationOverview),
  '/workflows/*': lazy(loadWorkflows),
  '/inspections': lazy(loadInspections),
  '/approvals': lazy(loadApprovals),
  '/skills/*': lazy(loadSkills),
  '/change-skills/*': lazy(loadChangeSkills),
  '/changes/*': lazy(loadChanges),
  '/mcp': lazy(loadMcp),

  '/knowledge/*': lazy(loadKnowledge),
  '/docs': legacyRedirect('/knowledge', { tab: 'search' }),

  '/settings/*': lazy(loadSettings),
};

/** Whether the navigation entry at this path has a real page behind it. */
export function isBuilt(path: string): boolean {
  return path in pages || `${path}/*` in pages;
}
