import { QueryClientProvider, type QueryClient } from '@tanstack/react-query';
import { flushSync } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { I18nextProvider } from 'react-i18next';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import { ReportExportDocument } from './ReportExportDocument';
import type { VersionExport } from './types';

function escapeHtml(raw: string): string {
  return raw
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

function safeFileName(title: string, id: number, version: number): string {
  const cleaned = title
    .replace(/[\\/:*?"<>|\u0000-\u001f]+/g, '-')
    .replace(/\s+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '')
    .slice(0, 64);
  return `${cleaned || `report-${id}`}-v${version}.html`;
}

function collectStylesheetCss(): string {
  const chunks: string[] = [];
  for (const sheet of Array.from(document.styleSheets)) {
    try {
      const rules = sheet.cssRules;
      if (!rules) continue;
      for (const rule of Array.from(rules)) {
        chunks.push(rule.cssText);
      }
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

const offlineFallbackCss = `
:root {
  --color-bg: #0b0b0f;
  --color-sidebar: #0f0f14;
  --color-panel: #121218;
  --color-panel-2: #1c1c24;
  --color-line: #26262f;
  --color-line-strong: #34343f;
  --color-fg: #ececf1;
  --color-muted: #a1a1ae;
  --color-dim: #7c7c8a;
  --color-accent: #6d4aff;
  --color-accent-fg: #a78bfa;
  --color-accent-soft: #1e1936;
  --color-accent-text: #c4b5fd;
  --color-ok: #4ade80;
  --color-ok-soft: #0f2a1a;
  --color-ok-line: #14532d;
  --color-warn: #fbbf24;
  --color-warn-soft: #2a1f0a;
  --color-bad: #f87171;
  --color-bad-soft: #2a1215;
  --color-bad-line: #7f1d1d;
  --color-bad-text: #fca5a5;
  --color-info: #60a5fa;
  --color-info-soft: #0f1f33;
  --color-code-bg: #08080b;
  --color-code-fg: #d4d4dc;
  --color-mark: #3b2f73;
  --color-bar: #3f3f4d;
  --color-series-1: #60a5fa;
  --color-series-2: #4ade80;
  --color-series-3: #fbbf24;
  --color-series-4: #a78bfa;
  --color-series-5: #f87171;
  --color-series-6: #2dd4bf;
  --color-topo-app-bg: #7c2d12;
  --color-topo-app-line: #f97316;
  --color-topo-app-fg: #ffedd5;
  --color-topo-svc-bg: #312e81;
  --color-topo-svc-line: #818cf8;
  --color-topo-svc-fg: #e0e7ff;
  --color-topo-wl-bg: #164e63;
  --color-topo-wl-line: #22d3ee;
  --color-topo-wl-fg: #cffafe;
  --color-topo-mw-bg: #064e3b;
  --color-topo-mw-line: #34d399;
  --color-topo-mw-fg: #d1fae5;
  --color-topo-dev-bg: #1e293b;
  --color-topo-dev-line: #64748b;
  --color-topo-dev-fg: #e2e8f0;
  --color-topo-net-bg: #27272a;
  --color-topo-net-line: #71717a;
  --color-topo-net-fg: #e4e4e7;
  --color-topo-card: #191921;
  --color-topo-card-line: #2e2e3a;
  --color-topo-flow: #5d7898;
  --font-sans: 'Segoe UI', -apple-system, BlinkMacSystemFont, 'PingFang SC', 'Microsoft YaHei', sans-serif;
  --font-mono: 'Cascadia Mono', 'SF Mono', Consolas, ui-monospace, monospace;
}
html, body {
  height: auto;
  margin: 0;
  background: var(--color-bg);
  color: var(--color-fg);
  font-family: var(--font-sans);
  font-size: 14px;
  line-height: 22px;
}
.report-export-page {
  max-width: 980px;
  margin: 0 auto;
  padding: 28px 24px 44px;
}
.report-export-page table {
  width: 100%;
  border-collapse: collapse;
}
`;

export function buildOfflineHtml(
  title: string,
  version: number,
  language: string,
  sanitizedBodyHtml: string,
  stylesheetCss: string,
): string {
  const css = `${stylesheetCss}\n${offlineFallbackCss}`.replace(/<\/style/gi, '<\\/style');
  return [
    '<!doctype html>',
    `<html lang="${escapeHtml(language)}">`,
    '<head>',
    '<meta charset="utf-8" />',
    '<meta name="viewport" content="width=device-width, initial-scale=1" />',
    `<meta http-equiv="Content-Security-Policy" content="script-src 'none'" />`,
    `<title>${escapeHtml(title)} · v${version}</title>`,
    `<style>${css}</style>`,
    '</head>',
    '<body>',
    `<main class="report-export-page report-print-sheet">${sanitizedBodyHtml}</main>`,
    '</body>',
    '</html>',
  ].join('\n');
}

/**
 * Renders the permission-filtered fixed snapshot into a completely script-free,
 * self-contained HTML file (styles & SVG charts embedded) and triggers browser download.
 */
export async function downloadOfflineHtml(
  data: VersionExport,
  queryClient: QueryClient,
): Promise<void> {
  await i18n.loadNamespaces(['reports', 'investigate', 'incidents', 'toolsets', 'common']);

  const host = document.createElement('div');
  const root = createRoot(host);
  try {
    flushSync(() => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <QueryClientProvider client={queryClient}>
            <TooltipProvider>
              <ReportExportDocument data={data} />
            </TooltipProvider>
          </QueryClientProvider>
        </I18nextProvider>,
      );
    });
    sanitizeExportHost(host);
    const renderedTitle = host.querySelector('h1')?.textContent?.trim();
    const rawTitle = renderedTitle || data.snapshot.header.title || `#${data.id}`;
    const docLang = i18n.resolvedLanguage || data.language || 'zh-CN';
    const html = buildOfflineHtml(rawTitle, data.version, docLang, host.innerHTML, collectStylesheetCss());

    const blob = new Blob([html], { type: 'text/html;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = safeFileName(rawTitle, data.id, data.version);
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 60_000);
  } finally {
    root.unmount();
  }
}
