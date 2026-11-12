import { lazy, type ComponentType, type LazyExoticComponent } from 'react';

export interface SettingsSection {
  /** Path segment under /settings, e.g. "edge" for /settings/edge. */
  path: string;
  /** A translation key such as 'settings:sections.about'; modules not yet translated still pass a literal, which is shown as is. */
  label: string;
  component: LazyExoticComponent<ComponentType>;
}

/**
 * The sections of the settings page, in display order. A module adds one line here for its
 * own section (data sources, models, Edge enrollment, notification channels, users, ...).
 */
export const settingsSections: SettingsSection[] = [
  { path: 'account', label: 'settings:sections.account', component: lazy(() => import('../pages/account/AccountSection').then(module => ({ default: module.AccountSection }))) },
  { path: 'models', label: 'settings:sections.models', component: lazy(() => import('../pages/llm/ModelsSection').then(module => ({ default: module.ModelsSection }))) },
  { path: 'investigation', label: 'settings:sections.investigation', component: lazy(() => import('../pages/investigate/AutoSection').then(module => ({ default: module.AutoSection }))) },
  { path: 'edge', label: 'settings:sections.edge', component: lazy(() => import('../pages/devices/EdgeSection').then(module => ({ default: module.EdgeSection }))) },
  { path: 'discovery', label: 'settings:sections.discovery', component: lazy(() => import('../pages/topology/DiscoverySection').then(module => ({ default: module.DiscoverySection }))) },
  { path: 'about', label: 'settings:sections.about', component: lazy(() => import('../pages/settings/AboutSection').then(module => ({ default: module.AboutSection }))) },
  { path: 'channels', label: 'settings:sections.channels', component: lazy(() => import('../pages/notify/ChannelsSection').then(module => ({ default: module.ChannelsSection }))) },
];
