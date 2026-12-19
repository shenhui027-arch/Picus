import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useLayoutEffect, useMemo, type ComponentType, type ReactNode } from 'react';
import { matchPath, Navigate, useLocation } from 'react-router';
import i18n from '../i18n';
import { IncidentsPage } from '../pages/incidents/IncidentsPage';
import { incidentDetailQuery, incidentReportsQuery } from '../pages/incidents/detailQueries';
import { preloadServicePage, ServiceRangeEnd } from '../pages/telemetry/servicesApi';
import { topologyMapQuery } from '../pages/topology/map/api';
import { lazyRetry as lazy } from './ErrorBoundary';

const loadHome = () => import('../pages/home/HomePage').then(module => ({ default: module.HomePage }));
const loadObserveOverview = () => import('../pages/overview/GroupOverviewPage').then(module => ({ default: () => <module.GroupOverviewPage group="observe" /> }));
const loadTopology = () => import('../pages/topology/TopologyPage').then(module => ({ default: module.TopologyPage }));
const loadServices = () => import('../pages/telemetry/ServicesPage').then(module => ({ default: module.ServicesRoutes }));
const loadExplore = () => import('../pages/telemetry/ExplorePage').then(module => ({ default: module.ExplorePage }));
const loadAssetsOverview = () => import('../pages/overview/GroupOverviewPage').then(module => ({ default: () => <module.GroupOverviewPage group="assets" /> }));
const loadDevices = () => import('../pages/devices/DevicesPage').then(module => ({ default: module.DevicesPage }));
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
const loadUsage = () => import('../pages/usage/UsagePage').then(module => ({ default: module.UsagePage }));
const loadAssistant = () => import('../pages/assistant/AssistantPage').then(module => ({ default: module.AssistantPage }));
const loadSettings = () => import('../pages/settings/SettingsPage').then(module => ({ default: module.SettingsPage }));

interface RoutePreloadEntry {
  pattern: string;
  namespaces: string[];
  loadChunk?: () => Promise<unknown>;
}

const routePreloads: RoutePreloadEntry[] = [
  { pattern: '/incidents/:id', namespaces: ['incidents', 'investigate', 'postmortem', 'silences', 'reports', 'assistant', 'toolsets', 'evidence'] },
  { pattern: '/incidents/*', namespaces: ['incidents', 'investigate'] },
  { pattern: '/alert-rules', namespaces: ['incidents', 'investigate'] },
  { pattern: '/devices/hosts/:id', namespaces: ['devices', 'silences', 'terminal', 'topology', 'restarts'], loadChunk: loadDevices },
  { pattern: '/devices/*', namespaces: ['devices'], loadChunk: loadDevices },
  { pattern: '/reports/:id/v/:version', namespaces: ['reports', 'investigate', 'toolsets', 'incidents'], loadChunk: loadReports },
  { pattern: '/reports/:id', namespaces: ['reports', 'investigate', 'toolsets', 'incidents'], loadChunk: loadReports },
  { pattern: '/reports/*', namespaces: ['reports'], loadChunk: loadReports },
  { pattern: '/usage', namespaces: ['usage', 'llm'], loadChunk: loadUsage },
  { pattern: '/terminal/sessions/:id', namespaces: ['terminal'], loadChunk: loadTerminalReplay },
  { pattern: '/terminal/w/:id', namespaces: ['terminal'], loadChunk: loadTerminalWorkspace },
  { pattern: '/terminal', namespaces: ['terminal'], loadChunk: loadTerminalSessions },
  { pattern: '/', namespaces: ['home'], loadChunk: loadHome },
  { pattern: '/assistant/*', namespaces: ['assistant'], loadChunk: loadAssistant },
  { pattern: '/observe', namespaces: ['home'], loadChunk: loadObserveOverview },
  { pattern: '/topology', namespaces: ['topology', 'topoRules'], loadChunk: loadTopology },
  { pattern: '/services/*', namespaces: ['telemetry'], loadChunk: loadServices },
  { pattern: '/explore', namespaces: ['telemetry'], loadChunk: loadExplore },
  { pattern: '/metrics', namespaces: ['telemetry'], loadChunk: loadExplore },
  { pattern: '/logs', namespaces: ['telemetry'], loadChunk: loadExplore },
  { pattern: '/traces', namespaces: ['telemetry'], loadChunk: loadExplore },
  { pattern: '/assets', namespaces: ['home'], loadChunk: loadAssetsOverview },
  { pattern: '/kube/*', namespaces: ['kube'], loadChunk: loadKube },
  { pattern: '/security', namespaces: ['security', 'hostRulesSecurity', 'hostRulesFault', 'hostRulesAnomaly', 'hostRulesMalware', 'incidents', 'devices', 'ui'], loadChunk: loadSecurity },
  { pattern: '/automation', namespaces: ['home'], loadChunk: loadAutomationOverview },
  { pattern: '/workflows/*', namespaces: ['workflows'], loadChunk: loadWorkflows },
  { pattern: '/inspections', namespaces: ['inspections'], loadChunk: loadInspections },
  { pattern: '/approvals', namespaces: ['actions'], loadChunk: loadApprovals },
  { pattern: '/skills/*', namespaces: ['skills'], loadChunk: loadSkills },
  { pattern: '/change-skills/*', namespaces: ['changeSkills', 'changeRuns'], loadChunk: loadChangeSkills },
  { pattern: '/changes/*', namespaces: ['changeSkills', 'changeRuns'], loadChunk: loadChanges },
  { pattern: '/mcp', namespaces: ['mcp'], loadChunk: loadMcp },
  { pattern: '/knowledge/*', namespaces: ['knowledge'], loadChunk: loadKnowledge },
  { pattern: '/docs', namespaces: ['knowledge'], loadChunk: loadKnowledge },
  { pattern: '/settings/*', namespaces: ['settings'], loadChunk: loadSettings },
];

const preloadedRoutes = new Set<string>();

/** Warm up the JS chunk and base i18n namespaces for a target path on hover/focus. */
export function preloadRoute(path: string) {
  const cleanPath = path.split(/[?#]/)[0] || '/';
  const entry = routePreloads.find(candidate => Boolean(matchPath(candidate.pattern, cleanPath)));
  if (!entry || preloadedRoutes.has(entry.pattern)) return;
  preloadedRoutes.add(entry.pattern);
  void i18n.loadNamespaces?.(entry.namespaces)?.catch(() => {});
  void entry.loadChunk?.().catch(() => {
    preloadedRoutes.delete(entry.pattern);
  });
}

async function loadTopologyWithNamespaces() {
  void i18n.loadNamespaces?.(['topology', 'topoRules']);
  return loadTopology();
}

async function loadServicesWithNamespaces() {
  void i18n.loadNamespaces?.('telemetry');
  return loadServices();
}

/** Overlap static assets with the session check. A failed import still goes through lazyRetry on navigation. */
export function warmInitialPage() {
  const { pathname } = window.location;
  const load = matchPath('/topology', pathname)
    ? loadTopologyWithNamespaces
    : matchPath('/services/*', pathname)
      ? loadServicesWithNamespaces
      : undefined;
  if (load) void load().catch(() => {});
  else preloadRoute(pathname);
}

/** Load first-render data and translations alongside the matched page chunk, after the access check. */
export function PagePreload({ children }: { children: ReactNode }) {
  const { pathname, search } = useLocation();
  // Freeze the first window across chunk loading and second boundaries. The mounted list owns URL edits and debounce.
  const end = useMemo(() => matchPath('/services', pathname) ? Math.floor(Date.now() / 1000) : undefined, [pathname]);
  const client = useQueryClient();
  // Queue the primary read ahead of background shell queries on connection-limited networks.
  useLayoutEffect(() => {
    if (matchPath('/topology', pathname)) void client.prefetchQuery(topologyMapQuery(null));
    else if (end !== undefined && !document.hidden) return preloadServicePage(client, search, end);
  }, [client, pathname, end]);
  useEffect(() => {
    const incident = matchPath('/incidents/:id', pathname);
    if (pathname === '/') void i18n.loadNamespaces('home');
    else if (matchPath('/devices/hosts/:id', pathname)) void i18n.loadNamespaces(['devices', 'silences', 'terminal', 'topology', 'restarts']);
    else if (matchPath('/devices/*', pathname)) void i18n.loadNamespaces('devices');
    else if (matchPath('/incidents', pathname)) void i18n.loadNamespaces(['incidents', 'investigate']);
    else if (incident) {
      void i18n.loadNamespaces(['incidents', 'investigate', 'postmortem', 'silences', 'reports', 'assistant', 'toolsets', 'evidence']);
      const id = incident.params.id;
      if (id && /^[1-9]\d*$/.test(id)) {
        void client.prefetchQuery(incidentDetailQuery(id));
        void client.prefetchQuery(incidentReportsQuery(id));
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
  '/': lazy(() => import('../pages/home/HomePage').then(module => ({ default: module.HomePage }))),
  '/incidents/*': IncidentsPage,
  '/alert-rules': legacyRedirect('/incidents', { view: 'rules' }),
  '/reports/*': lazy(() => import('../pages/reports/ReportsPage').then(module => ({ default: module.ReportsPage }))),
  '/usage': lazy(loadUsage),
  '/assistant/*': lazy(() => import('../pages/assistant/AssistantPage').then(module => ({ default: module.AssistantPage }))),

  '/observe': lazy(() => import('../pages/overview/GroupOverviewPage').then(module => ({ default: () => <module.GroupOverviewPage group="observe" /> }))),
  '/topology': lazy(loadTopology),
  '/services/*': lazy(loadServices),
  '/explore': lazy(() => import('../pages/telemetry/ExplorePage').then(module => ({ default: module.ExplorePage }))),
  '/metrics': legacyRedirect('/explore', { tab: 'metrics' }),
  '/logs': legacyRedirect('/explore', { tab: 'logs' }),
  '/traces': legacyRedirect('/explore', { tab: 'traces' }),

  '/assets': lazy(() => import('../pages/overview/GroupOverviewPage').then(module => ({ default: () => <module.GroupOverviewPage group="assets" /> }))),
  '/devices/*': lazy(() => import('../pages/devices/DevicesPage').then(module => ({ default: module.DevicesPage }))),
  '/kube/*': lazy(() => import('../pages/kube/KubePage').then(module => ({ default: module.KubePage }))),
  '/security': lazy(() => import('../pages/security/SecurityPage').then(module => ({ default: module.SecurityPage }))),
  '/terminal': lazy(() => import('../pages/terminal/SessionsPage').then(module => ({ default: module.SessionsPage }))),
  '/terminal/sessions/:id': lazy(() => import('../pages/terminal/ReplayPage').then(module => ({ default: module.ReplayPage }))),
  '/terminal/w/:id': lazy(() => import('../pages/terminal/workspace/WorkspacePage').then(module => ({ default: module.WorkspacePage }))),

  '/automation': lazy(() => import('../pages/overview/GroupOverviewPage').then(module => ({ default: () => <module.GroupOverviewPage group="automation" /> }))),
  '/workflows/*': lazy(() => import('../pages/workflows/WorkflowsPage').then(module => ({ default: module.WorkflowsPage }))),
  '/inspections': lazy(() => import('../pages/inspections/InspectionsPage').then(module => ({ default: module.InspectionsPage }))),
  '/approvals': lazy(() => import('../pages/actions/ApprovalsPage').then(module => ({ default: module.ApprovalsPage }))),
  '/skills/*': lazy(() => import('../pages/skills/SkillsPage').then(module => ({ default: module.SkillsPage }))),
  '/change-skills/*': lazy(() => import('../pages/changeSkills/ChangeSkillsPage').then(module => ({ default: module.ChangeSkillsPage }))),
  '/changes/*': lazy(() => import('../pages/changeSkills/ChangesRoutes').then(module => ({ default: module.ChangesRoutes }))),
  '/mcp': lazy(() => import('../pages/mcp/McpPage').then(module => ({ default: module.McpPage }))),

  '/knowledge/*': lazy(() => import('../pages/knowledge/KnowledgePage').then(module => ({ default: module.KnowledgePage }))),
  '/docs': legacyRedirect('/knowledge', { tab: 'search' }),

  '/settings/*': lazy(() => import('../pages/settings/SettingsPage').then(module => ({ default: module.SettingsPage }))),
};

/** Whether the navigation entry at this path has a real page behind it. */
export function isBuilt(path: string): boolean {
  return path in pages || `${path}/*` in pages;
}
