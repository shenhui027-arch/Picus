import { lazy, type ComponentType, type LazyExoticComponent } from 'react';

/**
 * The pages that exist, by route path. A module adds one line here when it builds its page;
 * every navigation entry without a line shows the "not built yet" placeholder.
 * A path may end in "/*" when the page has routes of its own below it.
 */
export const pages: Record<string, LazyExoticComponent<ComponentType>> = {
  '/': lazy(() => import('../pages/HomePage').then(module => ({ default: module.HomePage }))),
  '/devices': lazy(() => import('../pages/devices/DevicesPage').then(module => ({ default: module.DevicesPage }))),
  '/docs': lazy(() => import('../pages/knowledge/DocsPage').then(module => ({ default: module.DocsPage }))),
  '/knowledge/*': lazy(() => import('../pages/knowledge/KnowledgePage').then(module => ({ default: module.KnowledgePage }))),
  '/settings/*': lazy(() => import('../pages/settings/SettingsPage').then(module => ({ default: module.SettingsPage }))),
};

/** Whether the navigation entry at this path has a real page behind it. */
export function isBuilt(path: string): boolean {
  return path in pages || `${path}/*` in pages;
}
