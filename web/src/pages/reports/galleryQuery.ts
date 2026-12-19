import { useMemo } from 'react';
import { useSearchParams } from 'react-router';
import { usePagesGallery, usePageTemplates, usePersonalTemplates } from './api';
import type { PageTab } from './types';

export type GalleryTab = PageTab | 'templates';
type TimeWindow = 'all' | '24h' | '7d' | '30d';

export const validTabs: GalleryTab[] = [
  'all',
  'investigation',
  'postmortem',
  'inspection',
  'brief',
  'conversation',
  'templates',
];

function computeFromIso(win: TimeWindow): string | undefined {
  if (win === 'all') return undefined;
  const hours = win === '24h' ? 24 : win === '7d' ? 24 * 7 : 24 * 30;
  const bucketNow = Math.floor(Date.now() / 60_000) * 60_000;
  return new Date(bucketNow - hours * 3600 * 1000).toISOString();
}

// Start the data requests alongside the gallery chunk. The template counts are visible on every tab.
export function useGalleryQuery() {
  const [searchParams, setSearchParams] = useSearchParams();

  const rawTab = searchParams.get('tab') as GalleryTab | null;
  const activeTab: GalleryTab = rawTab && validTabs.includes(rawTab) ? rawTab : 'all';
  const urlQuery = searchParams.get('q') ?? '';
  const mineOnly = searchParams.get('mine') === 'true';
  const rawWindow = searchParams.get('window') as TimeWindow | null;
  const timeWindow: TimeWindow =
    rawWindow === '24h' || rawWindow === '7d' || rawWindow === '30d' ? rawWindow : 'all';
  const pageNum = Math.max(1, Number.parseInt(searchParams.get('page') ?? '1', 10) || 1);
  const fromIso = useMemo(() => computeFromIso(timeWindow), [timeWindow]);

  const galleryTab: PageTab = activeTab === 'templates' ? 'all' : activeTab;
  const gallery = usePagesGallery({
    tab: galleryTab,
    q: urlQuery || undefined,
    mine: mineOnly || undefined,
    from: fromIso,
    page: activeTab === 'templates' ? 1 : pageNum,
  });

  const templates = usePageTemplates();
  const personalTemplates = usePersonalTemplates();
  return { activeTab, urlQuery, mineOnly, timeWindow, pageNum, setSearchParams, gallery, templates, personalTemplates };
}
