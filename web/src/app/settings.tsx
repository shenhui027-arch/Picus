import { lazy, type ComponentType, type LazyExoticComponent } from 'react';

interface SettingsSection {
  /** Path segment under /settings, e.g. "edge" for /settings/edge. */
  path: string;
  /** A translation key such as 'settings:sections.about'; modules not yet translated still pass a literal, which is shown as is. */
  label: string;
  component: LazyExoticComponent<ComponentType>;
  /** Shown only to admins: the section manages the installation itself. */
  adminOnly?: boolean;
  /** The heading the section is listed under; sections of one group sit together. */
  group: SettingsGroup;
}

export type SettingsGroup = 'personal' | 'ai' | 'data' | 'system';

/**
 * The sections of the settings page, in display order. A module adds one line here for its
 * own section (data sources, models, Edge enrollment, notification channels, users, ...).
 */
export const settingsSections: SettingsSection[] = [
  { path: 'account', group: 'personal', label: 'settings:sections.account', component: lazy(() => import('../pages/account/AccountSection').then(module => ({ default: module.AccountSection }))) },
  { path: 'models', group: 'ai', label: 'settings:sections.models', component: lazy(() => import('../pages/llm/ModelsSection').then(module => ({ default: module.ModelsSection }))) },
  { path: 'investigation', group: 'ai', label: 'settings:sections.investigation', component: lazy(() => import('../pages/investigate/AutoSection').then(module => ({ default: module.AutoSection }))) },
  { path: 'redaction', group: 'ai', label: 'settings:sections.redaction', component: lazy(() => import('../pages/redaction/RedactionSection').then(module => ({ default: module.RedactionSection }))) },
  { path: 'site-notes', group: 'ai', label: 'settings:sections.siteNotes', component: lazy(() => import('../pages/investigate/SiteNotesSection').then(module => ({ default: module.SiteNotesSection }))) },
  { path: 'datasources', group: 'data', label: 'settings:sections.datasources', adminOnly: true, component: lazy(() => import('../pages/settings/DataSourcesSection').then(module => ({ default: module.DataSourcesSection }))) },
  { path: 'edge', group: 'data', label: 'settings:sections.edge', component: lazy(() => import('../pages/devices/EdgeSection').then(module => ({ default: module.EdgeSection }))) },
  { path: 'kubernetes', group: 'data', label: 'settings:sections.kubernetes', adminOnly: true, component: lazy(() => import('../pages/kube/ClustersSection').then(module => ({ default: module.ClustersSection }))) },
  { path: 'discovery', group: 'data', label: 'settings:sections.discovery', component: lazy(() => import('../pages/topology/DiscoverySection').then(module => ({ default: module.DiscoverySection }))) },
  { path: 'users', group: 'system', label: 'settings:sections.users', adminOnly: true, component: lazy(() => import('../pages/settings/UsersSection').then(module => ({ default: module.UsersSection }))) },
  { path: 'api-tokens', group: 'system', label: 'settings:sections.apiTokens', adminOnly: true, component: lazy(() => import('../pages/settings/APITokensSection').then(module => ({ default: module.APITokensSection }))) },
  { path: 'imbot', group: 'system', label: 'settings:sections.imbot', adminOnly: true, component: lazy(() => import('../pages/imbot/BotsSection').then(module => ({ default: module.BotsSection }))) },
  { path: 'audit', group: 'system', label: 'settings:sections.audit', adminOnly: true, component: lazy(() => import('../pages/settings/AuditSection').then(module => ({ default: module.AuditSection }))) },
  { path: 'about', group: 'system', label: 'settings:sections.about', component: lazy(() => import('../pages/settings/AboutSection').then(module => ({ default: module.AboutSection }))) },
];
