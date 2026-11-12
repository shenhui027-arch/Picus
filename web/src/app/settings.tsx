import { lazy, type ComponentType, type LazyExoticComponent } from 'react';

export interface SettingsSection {
  /** Path segment under /settings, e.g. "edge" for /settings/edge. */
  path: string;
  label: string;
  component: LazyExoticComponent<ComponentType>;
}

/**
 * The sections of the settings page, in display order. A module adds one line here for its
 * own section (data sources, models, Edge enrollment, notification channels, users, ...).
 */
export const settingsSections: SettingsSection[] = [
  { path: 'models', label: '模型', component: lazy(() => import('../pages/llm/ModelsSection').then(module => ({ default: module.ModelsSection }))) },
  { path: 'investigation', label: '自动调查', component: lazy(() => import('../pages/investigate/AutoSection').then(module => ({ default: module.AutoSection }))) },
  { path: 'edge', label: 'Edge 代理', component: lazy(() => import('../pages/devices/EdgeSection').then(module => ({ default: module.EdgeSection }))) },
  { path: 'about', label: '关于', component: lazy(() => import('../pages/settings/AboutSection').then(module => ({ default: module.AboutSection }))) },
  { path: 'channels', label: '通知渠道', component: lazy(() => import('../pages/notify/ChannelsSection').then(module => ({ default: module.ChannelsSection }))) },
];
