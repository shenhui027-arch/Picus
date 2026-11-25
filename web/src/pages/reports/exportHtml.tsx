import { QueryClientProvider, type QueryClient } from '@tanstack/react-query';
import { flushSync } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { I18nextProvider } from 'react-i18next';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import { localizeSnapshotBlocks } from './blocks/PageView';
import exportStylesCss from './exportStyles.css?raw';
import { cleanReportConclusion, formatReportLabelParams } from './labels';
import { coverPreviewChartSize, coverPreviewKey, paginateSlides, slideChartSize } from './paginateSlides';
import printCss from './print.css?raw';
import { buildReportDoc, type ReportDoc } from './reportDoc';
import { inferReportTemplateKey, ReportExportDocument } from './ReportExportDocument';
import type { PageSnapshot, ResolvedBlock, VersionExport } from './types';

function escapeHtml(raw: string): string {
  return raw
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

function sanitizePart(raw: string, maxLen: number): string {
  return raw
    .replace(/[\\/:*?"<>|\u0000-\u001f]+/g, '-')
    .replace(/\s+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '')
    .slice(0, maxLen);
}

/** Formats export filename as `报告类型-对象-日期` (with version suffix). */
export function formatExportFileName(doc: ReportDoc, ext = 'html'): string {
  const kind = sanitizePart(doc.cover.kind, 32) || 'report';
  const rawObj = doc.cover.object && doc.cover.object !== '—' ? sanitizePart(doc.cover.object, 32) : '';
  const datePattern = /(\d{4})-(\d{2})-(\d{2})/;
  const dateMatch = doc.cover.period?.end.match(datePattern)
    ?? doc.cover.period?.start.match(datePattern)
    ?? doc.cover.generatedAt.match(datePattern);
  const dateStr = dateMatch ? `${dateMatch[1]}${dateMatch[2]}${dateMatch[3]}` : '';
  const ver = sanitizePart(doc.cover.version, 12);
  const parts = [kind, rawObj, dateStr, ver].filter(Boolean);
  return `${parts.join('-')}.${ext}`;
}

const SKIP_SELECTOR_PREFIXES = ['.sc-', '.auth-', '.sidebar', '.chat-', '.term-', '.assistant-dock', '.xy-flow', '.xterm', '.ui-skeleton', '.ui-pop', '.ui-drawer', '.ui-toast'];

function selectorUsesClass(selectorText: string, usedClasses: Set<string>): boolean {
  if (SKIP_SELECTOR_PREFIXES.some(prefix => selectorText.includes(prefix))) {
    return false;
  }
  const matches = selectorText.match(/\.([a-zA-Z_\\][a-zA-Z0-9_\\:/[\]-]*)/g);
  if (!matches || matches.length === 0) {
    // Keep element-level selectors (table, th, td, h1, etc.) unless tied to skipped shells.
    return /^(?:html|body|\*|:root|article|header|footer|section|nav|figure|figcaption|table|thead|tbody|tr|th|td|ul|ol|li|dl|dt|dd|code|pre|svg|mark)\b/i.test(
      selectorText.trim(),
    );
  }
  return matches.some(raw => {
    const clean = raw.slice(1).replace(/\\(.)/g, '$1');
    return usedClasses.has(clean);
  });
}

function collectUsedExportCss(host: HTMLElement): string {
  const usedClasses = new Set<string>();
  usedClasses.add('report-export-page');
  usedClasses.add('report-print-sheet');
  usedClasses.add('report-theme-light');
  for (const el of Array.from(host.querySelectorAll('*'))) {
    el.classList.forEach(cls => usedClasses.add(cls));
  }

  const chunks: string[] = [];
  const visitRules = (rules: CSSRuleList, into: string[]) => {
    for (const rule of Array.from(rules)) {
      if (rule instanceof CSSStyleRule) {
        if (selectorUsesClass(rule.selectorText, usedClasses)) {
          into.push(rule.cssText);
        }
      } else if (rule instanceof CSSMediaRule) {
        const mediaText = rule.conditionText || rule.media.mediaText;
        if (mediaText === 'print') continue;
        const inner: string[] = [];
        visitRules(rule.cssRules, inner);
        if (inner.length > 0) {
          into.push(`@media ${mediaText} {\n${inner.join('\n')}\n}`);
        }
      } else if (typeof CSSLayerBlockRule !== 'undefined' && rule instanceof CSSLayerBlockRule) {
        const inner: string[] = [];
        visitRules(rule.cssRules, inner);
        if (inner.length > 0) {
          into.push(inner.join('\n'));
        }
      }
    }
  };

  for (const sheet of Array.from(document.styleSheets)) {
    try {
      if (!sheet.cssRules) continue;
      visitRules(sheet.cssRules, chunks);
    } catch {
      // Ignore cross-origin or unreadable stylesheets.
    }
  }
  return chunks.join('\n');
}

function sanitizeExportHost(host: HTMLElement): void {
  host.querySelectorAll('script, iframe, object, embed, [data-export-hide]').forEach(el => el.remove());

  for (const btn of Array.from(host.querySelectorAll('button'))) {
    const div = document.createElement('div');
    const cls = btn.getAttribute('class');
    const style = btn.getAttribute('style');
    if (cls) div.setAttribute('class', cls);
    if (style) div.setAttribute('style', style);
    while (btn.firstChild) div.appendChild(btn.firstChild);
    btn.replaceWith(div);
  }

  for (const el of Array.from(host.querySelectorAll('*'))) {
    for (const attr of Array.from(el.attributes)) {
      const name = attr.name.toLowerCase();
      if (name.startsWith('on')) {
        el.removeAttribute(attr.name);
      } else if ((name === 'href' || name === 'src') && /^\s*javascript:/i.test(attr.value)) {
        el.removeAttribute(attr.name);
      }
    }
  }
}

export function buildOfflineHtml(
  title: string,
  version: number,
  language: string,
  sanitizedBodyHtml: string,
  stylesheetCss: string,
  _theme?: 'light' | 'dark',
): string {
  const css = `${stylesheetCss}\n${printCss}\n${exportStylesCss}`.replace(/<\/style/gi, '<\\/style');
  return [
    '<!doctype html>',
    `<html lang="${escapeHtml(language)}" data-theme="light">`,
    '<head>',
    '<meta charset="utf-8" />',
    '<meta name="viewport" content="width=device-width, initial-scale=1" />',
    `<meta http-equiv="Content-Security-Policy" content="script-src 'none'" />`,
    `<title>${escapeHtml(title)} · v${version}</title>`,
    `<style>${css}</style>`,
    '</head>',
    '<body class="report-theme-light">',
    `<main class="report-export-page report-print-sheet report-theme-light">${sanitizedBodyHtml}</main>`,
    '</body>',
    '</html>',
  ].join('\n');
}

/**
 * Renders the permission-filtered fixed snapshot into a completely script-free,
 * self-contained light HTML file (same A4 ReportDocumentView, ECharts SSR SVG charts embedded)
 * and triggers browser download.
 */
export async function downloadOfflineHtml(
  data: VersionExport,
  queryClient: QueryClient,
  opts?: { theme?: 'light' | 'dark'; layout?: 'document' | 'slides' },
): Promise<void> {
  await i18n.loadNamespaces(['reports', 'investigate', 'incidents', 'toolsets', 'topology', 'common']);

  const layout = opts?.layout ?? 'document';
  const lang = data.language || i18n.resolvedLanguage || 'zh-CN';
  const tReports = i18n.getFixedT(lang, 'reports');
  const tInv = i18n.getFixedT(lang, 'investigate');
  const resolveLabel = (key?: string, fallback?: string, params?: Record<string, unknown>) => {
    if (!key) return fallback ?? '';
    if (key.startsWith('investigate.systemGaps.')) {
      const code = key.slice('investigate.systemGaps.'.length);
      return tInv(`systemGaps.${code}`, { ...(params ?? {}), defaultValue: fallback || code });
    }
    return tReports(key, { ...formatReportLabelParams(key, params, data.timezone), defaultValue: fallback || key });
  };
  const resolveSliceLabel = (key?: string, label?: string) => {
    if (key === 'pass' || key === 'warn' || key === 'fail' || key === 'nodata') {
      return tReports(`pages.inspection.${key}`, {
        defaultValue: tReports(`table.values.${key}`, { defaultValue: label || key }),
      });
    }
    if (key) return tReports(`table.values.${key}`, { defaultValue: label || key });
    return label || '—';
  };

  const localized = localizeSnapshotBlocks(
    data.snapshot.blocks ?? [],
    data.snapshot.warnings,
    resolveLabel,
    tReports,
  );
  const chartSizes = new Map<string, { width: number; height?: number }>();
  const extraCharts: { key: string; block: ResolvedBlock; width: number; height?: number; compact?: boolean }[] = [];
  if (layout === 'slides') {
    const title =
      resolveLabel(data.snapshot.header.title_key, data.snapshot.header.title) ||
      tReports('detail.loadingTitle', { id: data.id });
    const slides = paginateSlides(data.snapshot, localized, {
      title,
      titleFallback: tReports('detail.loadingTitle', { id: data.id }),
      appendixTitle: tReports('export.appendixTitle'),
      partLabel: (part, total) => tReports('export.partOfTotal', { part, total }),
      cleanText: raw => cleanReportConclusion(raw, data.snapshot.warnings),
      resolveLabel,
      defaultBlockTitle: block =>
        block.title || tReports(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type }),
    });
    const coverPreview = slides[0]?.cover?.previewBlock;
    if (coverPreview?.type === 'chart') {
      const size = coverPreviewChartSize(slides[0].blocks.length > 0);
      extraCharts.push({
        key: coverPreviewKey(coverPreview.key),
        block: coverPreview,
        width: size.width,
        height: size.height,
        compact: true,
      });
    }
    for (const slide of slides) {
      slide.blocks.forEach((block, idx) => {
        if (block.type === 'chart') {
          chartSizes.set(block.key, slideChartSize(slide, idx));
        }
      });
    }
  }
  const { prerenderSnapshotCharts } = await import('./blocks/chart/ssrChart');
  const prerenderedCharts = await prerenderSnapshotCharts(localized, {
    theme: 'light',
    mode: layout === 'slides' ? 'slide-16x9' : 'print-a4',
    timezone: data.timezone,
    resolveSliceLabel,
    sizeForBlock: block =>
      layout === 'slides'
        ? chartSizes.get(block.key) ?? { width: 1120, height: 360 }
        : block.width === 'half'
          ? { width: 320, height: 196 }
          : { width: 660, height: 250 },
    extraCharts,
  });

  const resolvedTpl = inferReportTemplateKey(data.snapshot);
  const existingReportNo = (data.snapshot.header as { report_no?: string }).report_no;
  const prefix = resolvedTpl === 'incident-postmortem' || resolvedTpl === 'rca-investigation' ? 'INC' : 'RPT';
  const enrichedSnapshot: PageSnapshot = {
    ...data.snapshot,
    timezone: data.timezone || data.snapshot.timezone,
    header: {
      ...data.snapshot.header,
      ...(existingReportNo ? {} : data.id > 0 ? { report_no: `${prefix}-${data.id}` } : {}),
      status: data.status,
      object: data.object,
      version: data.version,
      generated_at: data.exported_at,
    } as PageSnapshot['header'],
  };
  const doc = buildReportDoc(
    enrichedSnapshot,
    resolvedTpl,
    lang,
    data.timezone || data.snapshot.timezone || 'UTC',
  );

  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    flushSync(() => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <QueryClientProvider client={queryClient}>
            <TooltipProvider>
              <ReportExportDocument
                data={data}
                layout={layout}
                theme="light"
                prerenderedCharts={prerenderedCharts}
              />
            </TooltipProvider>
          </QueryClientProvider>
        </I18nextProvider>,
      );
    });
    sanitizeExportHost(host);
    const rawTitle = doc.cover.title || host.querySelector('h1')?.textContent?.trim() || `#${data.id}`;
    const bodyText = host.textContent ?? '';
    const hasCjk = /[\u4e00-\u9fff]/.test(bodyText);
    const docLang = data.language || (hasCjk ? 'zh-CN' : i18n.resolvedLanguage || 'en');
    const html = buildOfflineHtml(
      rawTitle,
      data.version,
      docLang,
      host.innerHTML,
      collectUsedExportCss(host),
    );

    const blob = new Blob([html], { type: 'text/html;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = formatExportFileName(doc, 'html');
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
  } finally {
    root.unmount();
  }
}
