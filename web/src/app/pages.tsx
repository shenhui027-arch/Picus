import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useLayoutEffect, useMemo, type ComponentType, type ReactNode } from 'react';
import { matchPath, Navigate, useLocation } from 'react-router';
import i18n from '../i18n';
import { IncidentsPage } from '../pages/incidents/IncidentsPage';
import { incidentDetailQuery, incidentReportsQuery } from '../pages/incidents/detailQueries';
import { preloadServicePage, ServiceRangeEnd } from '../pages/telemetry/servicesApi';
import { topologyMapQuery } from '../pages/topology/map/api';
import { lazyRetry as lazy } from './ErrorBoundary';

async function loadTopology() {
  void i18n.loadNamespaces(['topology', 'topoRules']);
  return { default: (await import('../pages/topology/TopologyPage')).TopologyPage };
}

async function loadServices() {
  void i18n.loadNamespaces('telemetry');
  return { default: (await import('../pages/telemetry/ServicesPage')).ServicesRoutes };
}

/** Overlap static assets with the session check. A failed import still goes through lazyRetry on navigation. */
export function warmInitialPage() {
  const { pathname } = window.location;
  const load = matchPath('/topology', pathname) ? loadTopology : matchPath('/services', pathname) ? loadServices : undefined;
  void load?.().catch(() => {});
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
