import type { ComponentType } from 'react';
import { lazyRetry as lazy } from './ErrorBoundary';

/**
 * The pages that exist, by route path. A module adds one line here when it builds its page;
 * every navigation entry without a line shows the "not built yet" placeholder.
 * A path may end in "/*" when the page has routes of its own below it.
 */
export const pages: Record<string, ComponentType> = {
  '/': lazy(() => import('../pages/home/HomePage').then(module => ({ default: module.HomePage }))),
  '/services/*': lazy(() => import('../pages/telemetry/ServicesPage').then(module => ({ default: module.ServicesRoutes }))),
  '/metrics': lazy(() => import('../pages/telemetry/MetricsPage').then(module => ({ default: module.MetricsPage }))),
  '/logs': lazy(() => import('../pages/telemetry/LogsPage').then(module => ({ default: module.LogsPage }))),
  '/traces': lazy(() => import('../pages/telemetry/TracesPage').then(module => ({ default: module.TracesPage }))),
  '/alert-rules': lazy(() => import('../pages/alertrules/AlertRulesPage').then(module => ({ default: module.AlertRulesPage }))),
  '/incidents/*': lazy(() => import('../pages/incidents/IncidentsPage').then(module => ({ default: module.IncidentsPage }))),
  '/topology': lazy(() => import('../pages/topology/TopologyPage').then(module => ({ default: module.TopologyPage }))),
  '/assistant/*': lazy(() => import('../pages/assistant/AssistantPage').then(module => ({ default: module.AssistantPage }))),
  '/workflows/*': lazy(() => import('../pages/workflows/WorkflowsPage').then(module => ({ default: module.WorkflowsPage }))),
  '/skills/*': lazy(() => import('../pages/skills/SkillsPage').then(module => ({ default: module.SkillsPage }))),
  '/kube/*': lazy(() => import('../pages/kube/KubePage').then(module => ({ default: module.KubePage }))),
  '/terminal': lazy(() => import('../pages/terminal/SessionsPage').then(module => ({ default: module.SessionsPage }))),
  '/terminal/sessions/:id': lazy(() => import('../pages/terminal/ReplayPage').then(module => ({ default: module.ReplayPage }))),
  '/terminal/w/:id': lazy(() => import('../pages/terminal/workspace/WorkspacePage').then(module => ({ default: module.WorkspacePage }))),
  '/devices/*': lazy(() => import('../pages/devices/DevicesPage').then(module => ({ default: module.DevicesPage }))),
  '/docs': lazy(() => import('../pages/knowledge/DocsPage').then(module => ({ default: module.DocsPage }))),
  '/knowledge/*': lazy(() => import('../pages/knowledge/KnowledgePage').then(module => ({ default: module.KnowledgePage }))),
  '/mcp': lazy(() => import('../pages/mcp/McpPage').then(module => ({ default: module.McpPage }))),
  '/approvals': lazy(() => import('../pages/actions/ApprovalsPage').then(module => ({ default: module.ApprovalsPage }))),
  '/inspections': lazy(() => import('../pages/inspections/InspectionsPage').then(module => ({ default: module.InspectionsPage }))),
  '/security': lazy(() => import('../pages/security/SecurityPage').then(module => ({ default: module.SecurityPage }))),
  '/settings/*': lazy(() => import('../pages/settings/SettingsPage').then(module => ({ default: module.SettingsPage }))),
};

/** Whether the navigation entry at this path has a real page behind it. */
export function isBuilt(path: string): boolean {
  return path in pages || `${path}/*` in pages;
}
