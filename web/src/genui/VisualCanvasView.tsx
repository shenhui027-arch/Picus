import { ShieldAlert, Sparkles } from 'lucide-react';
import { useContext, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useA2uiReply } from './context';
import { EvidenceContext } from './evidence';
import { actionMessage, isObject } from './format';
import { SourceContext, useSource } from './source';

export const CANVAS_MAX_HTML_BYTES = 12000;
export const CANVAS_MAX_CSS_BYTES = 6000;
export const CANVAS_MAX_SCRIPT_BYTES = 6000;
export const CANVAS_MIN_HEIGHT = 120;
export const CANVAS_MAX_HEIGHT = 640;
export const CANVAS_DEFAULT_HEIGHT = 320;
const CANVAS_ASK_COOLDOWN_MS = 1500;
const CANVAS_ASK_MAX_LEN = 500;

export const CANVAS_CSP =
  "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none';";

/** Exact forbidden substrings (case-insensitive) synced with server/internal/genui/values.go. */
export const CANVAS_FORBIDDEN_PATTERNS = [
  'http://',
  'https://',
  '//',
  '<script',
  '<iframe',
  '<object',
  '<embed',
  '<link',
  '<meta',
  '<base',
  '@import',
  'fetch(',
  'xmlhttprequest',
  'websocket',
  'eventsource',
  'navigator.sendbeacon',
  'import(',
  'document.cookie',
  'localstorage',
  'sessionstorage',
  'indexeddb',
  'window.parent',
  'window.top',
  'parent.',
  'top.',
  'eval(',
] as const;

/** Case-sensitive forbidden patterns (block `new Function(...)` while allowing `function()` callbacks). */
export const CANVAS_FORBIDDEN_EXACT = ['Function('] as const;

const MIRRORED_CSS_VARS = [
  '--color-bg',
  '--color-panel',
  '--color-panel-2',
  '--color-field',
  '--color-float',
  '--color-line',
  '--color-line-strong',
  '--color-fg',
  '--color-muted',
  '--color-dim',
  '--color-accent',
  '--color-accent-fg',
  '--color-accent-soft',
  '--color-accent-text',
  '--color-brand',
  '--color-ok',
  '--color-ok-soft',
  '--color-ok-line',
  '--color-warn',
  '--color-warn-soft',
  '--color-bad',
  '--color-bad-soft',
  '--color-bad-line',
  '--color-info',
  '--color-info-soft',
  '--color-series-1',
  '--color-series-2',
  '--color-series-3',
  '--color-series-4',
  '--color-series-5',
  '--color-series-6',
  '--font-sans',
  '--font-mono',
  '--ease-smooth',
] as const;

const DARK_FALLBACK_VARS: Record<string, string> = {
  '--color-bg': '#0c0e12',
  '--color-panel': '#151921',
  '--color-panel-2': '#1f2530',
  '--color-field': '#0f1218',
  '--color-float': '#1b202a',
  '--color-line': '#272e3b',
  '--color-line-strong': '#3d4657',
  '--color-fg': '#f1f5f9',
  '--color-muted': '#b0bac9',
  '--color-dim': '#94a3b8',
  '--color-accent': '#cefa46',
  '--color-accent-fg': '#cefa46',
  '--color-accent-soft': 'color-mix(in srgb, #cefa46 12%, #151921)',
  '--color-accent-text': 'color-mix(in srgb, #cefa46 84%, #f1f5f9)',
  '--color-brand': '#cefa46',
  '--color-ok': '#6dceaa',
  '--color-ok-soft': '#122a23',
  '--color-ok-line': '#255241',
  '--color-warn': '#f7bc63',
  '--color-warn-soft': '#2e2414',
  '--color-bad': '#ff7e79',
  '--color-bad-soft': '#331920',
  '--color-bad-line': '#682d39',
  '--color-info': '#60a5fa',
  '--color-info-soft': '#15253d',
  '--color-series-1': '#60a5fa',
  '--color-series-2': '#2dd4bf',
  '--color-series-3': '#a78bfa',
  '--color-series-4': '#f472b6',
  '--color-series-5': '#f5b841',
  '--color-series-6': '#94a3b8',
  '--font-sans': 'system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif',
  '--font-mono': 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
  '--ease-smooth': 'cubic-bezier(0.22, 1, 0.36, 1)',
};

const LIGHT_FALLBACK_VARS: Record<string, string> = {
  '--color-bg': '#ebecee',
  '--color-panel': '#fdfdfe',
  '--color-panel-2': '#ebecee',
  '--color-field': '#ffffff',
  '--color-float': '#ffffff',
  '--color-line': '#dddde1',
  '--color-line-strong': '#bcbbbf',
  '--color-fg': '#141419',
  '--color-muted': '#45464e',
  '--color-dim': '#62636d',
  '--color-accent': '#2457d6',
  '--color-accent-fg': '#2457d6',
  '--color-accent-soft': 'color-mix(in srgb, #2457d6 9%, #fdfdfe)',
  '--color-accent-text': '#2457d6',
  '--color-brand': '#2457d6',
  '--color-ok': '#20664f',
  '--color-ok-soft': '#e2f3eb',
  '--color-ok-line': '#addeca',
  '--color-warn': '#864e16',
  '--color-warn-soft': '#fcf0dc',
  '--color-bad': '#ac1637',
  '--color-bad-soft': '#fbe8ee',
  '--color-bad-line': '#f3c0c9',
  '--color-info': '#385a76',
  '--color-info-soft': '#e6ebf5',
  '--color-series-1': '#2457d6',
  '--color-series-2': '#337f89',
  '--color-series-3': '#9a7419',
  '--color-series-4': '#916181',
  '--color-series-5': '#6369a3',
  '--color-series-6': '#73757e',
  '--font-sans': 'system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif',
  '--font-mono': 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
  '--ease-smooth': 'cubic-bezier(0.22, 1, 0.36, 1)',
};

const utf8Encoder = new TextEncoder();

export function utf8ByteLength(value: string): number {
  return utf8Encoder.encode(value).length;
}

export function clampCanvasHeight(value: unknown): number {
  if (typeof value !== 'number' || !Number.isFinite(value)) return CANVAS_DEFAULT_HEIGHT;
  return Math.max(CANVAS_MIN_HEIGHT, Math.min(CANVAS_MAX_HEIGHT, Math.round(value)));
}

const CANVAS_SAFE_URL_RE = /^\s*(?:"#[A-Za-z_][A-Za-z0-9_:-]*"|'#[A-Za-z_][A-Za-z0-9_:-]*'|#[A-Za-z_][A-Za-z0-9_:-]*)\s*\)/;

function hasForbiddenCanvasURL(lower: string): boolean {
  let offset = 0;
  while (offset < lower.length) {
    const idx = lower.indexOf('url(', offset);
    if (idx < 0) return false;
    const after = idx + 4;
    const match = CANVAS_SAFE_URL_RE.exec(lower.slice(after));
    if (!match) return true;
    offset = after + match[0].length;
  }
  return false;
}

function hasForbiddenPattern(source: string): boolean {
  const lower = source.toLowerCase();
  return (
    CANVAS_FORBIDDEN_PATTERNS.some(pattern => lower.includes(pattern)) ||
    hasForbiddenCanvasURL(lower) ||
    CANVAS_FORBIDDEN_EXACT.some(pattern => source.includes(pattern))
  );
}

/** Shared security validator used in both surface.ts and VisualCanvasView.tsx. */
export function isSafeCanvasSpec(spec: { html?: unknown; css?: unknown; script?: unknown }): boolean {
  if (typeof spec.html !== 'string' || !spec.html.trim() || utf8ByteLength(spec.html) > CANVAS_MAX_HTML_BYTES) {
    return false;
  }
  if (spec.css !== undefined && (typeof spec.css !== 'string' || utf8ByteLength(spec.css) > CANVAS_MAX_CSS_BYTES)) {
    return false;
  }
  if (spec.script !== undefined && (typeof spec.script !== 'string' || utf8ByteLength(spec.script) > CANVAS_MAX_SCRIPT_BYTES)) {
    return false;
  }
  if (hasForbiddenPattern(spec.html)) return false;
  if (spec.css && hasForbiddenPattern(spec.css)) return false;
  if (spec.script && hasForbiddenPattern(spec.script)) return false;
  return true;
}

export type CanvasTheme = 'dark' | 'light';

export function readHostCanvasTheme(): { theme: CanvasTheme; vars: Record<string, string> } {
  if (typeof document === 'undefined' || typeof getComputedStyle === 'undefined') {
    return { theme: 'dark', vars: { ...DARK_FALLBACK_VARS } };
  }
  const root = document.documentElement;
  const theme: CanvasTheme =
    root.dataset.theme === 'light' || root.classList.contains('report-theme-light') ? 'light' : 'dark';
  const defaults = theme === 'light' ? LIGHT_FALLBACK_VARS : DARK_FALLBACK_VARS;
  const style = getComputedStyle(root);
  const vars: Record<string, string> = {};
  for (const name of MIRRORED_CSS_VARS) {
    const value = style.getPropertyValue(name).trim();
    vars[name] = value || defaults[name];
  }
  return { theme, vars };
}

function sanitizeInlineStyle(css: string): string {
  return css.replace(/<\/style/gi, '<\\/style');
}

function sanitizeInlineScript(script: string): string {
  return script.replace(/<\/script/gi, '<\\/script');
}

const SEMANTIC_CANVAS_CSS = `
:root {
  color-scheme: dark;
  --color-ink: var(--color-fg);
  --c-blue-fg: #93c5fd; --c-blue-bg: rgba(59, 130, 246, 0.16); --c-blue-border: rgba(96, 165, 250, 0.42); --c-blue-solid: #60a5fa;
  --c-cyan-fg: #67e8f9; --c-cyan-bg: rgba(6, 182, 212, 0.16); --c-cyan-border: rgba(34, 211, 238, 0.42); --c-cyan-solid: #22d3ee;
  --c-violet-fg: #c4b5fd; --c-violet-bg: rgba(139, 92, 246, 0.16); --c-violet-border: rgba(167, 139, 250, 0.42); --c-violet-solid: #a78bfa;
  --c-rose-fg: #fda4af; --c-rose-bg: rgba(244, 63, 94, 0.16); --c-rose-border: rgba(251, 113, 133, 0.42); --c-rose-solid: #fb7185;
  --c-amber-fg: #fcd34d; --c-amber-bg: rgba(245, 158, 11, 0.16); --c-amber-border: rgba(251, 191, 36, 0.42); --c-amber-solid: #fbbf24;
  --c-emerald-fg: #6ee7b7; --c-emerald-bg: rgba(16, 185, 129, 0.16); --c-emerald-border: rgba(52, 211, 153, 0.42); --c-emerald-solid: #34d399;
  --c-slate-fg: #cbd5e1; --c-slate-bg: rgba(148, 163, 184, 0.14); --c-slate-border: rgba(148, 163, 184, 0.36); --c-slate-solid: #94a3b8;
  --c-signal-fg: var(--color-accent-fg); --c-signal-bg: var(--color-accent-soft); --c-signal-border: color-mix(in srgb, var(--color-accent-fg) 46%, transparent); --c-signal-solid: var(--color-accent-fg);
}
html[data-theme="light"] {
  color-scheme: light;
  --c-blue-fg: #1d4ed8; --c-blue-bg: #eff6ff; --c-blue-border: #93c5fd; --c-blue-solid: #2563eb;
  --c-cyan-fg: #0e7490; --c-cyan-bg: #ecfeff; --c-cyan-border: #67e8f9; --c-cyan-solid: #0891b2;
  --c-violet-fg: #6d28d9; --c-violet-bg: #f5f3ff; --c-violet-border: #c4b5fd; --c-violet-solid: #7c3aed;
  --c-rose-fg: #be123c; --c-rose-bg: #fff1f2; --c-rose-border: #fda4af; --c-rose-solid: #e11d48;
  --c-amber-fg: #92400e; --c-amber-bg: #fffbeb; --c-amber-border: #fcd34d; --c-amber-solid: #d97706;
  --c-emerald-fg: #047857; --c-emerald-bg: #ecfdf5; --c-emerald-border: #6ee7b7; --c-emerald-solid: #059669;
  --c-slate-fg: #334155; --c-slate-bg: #f1f5f9; --c-slate-border: #cbd5e1; --c-slate-solid: #64748b;
  --c-signal-fg: var(--color-accent-fg); --c-signal-bg: var(--color-accent-soft); --c-signal-border: color-mix(in srgb, var(--color-accent-fg) 40%, transparent); --c-signal-solid: var(--color-accent-fg);
}
*, *::before, *::after { box-sizing: border-box; }
html, body {
  margin: 0;
  padding: 0;
  background: var(--color-panel, transparent);
  color: var(--color-fg);
  font-family: var(--font-sans);
  font-size: 13px;
  line-height: 1.5;
  -webkit-font-smoothing: antialiased;
}
body { padding: 14px; overflow-x: auto; }
svg { max-width: 100%; height: auto; display: block; }
.c-blue { --c-fg: var(--c-blue-fg); --c-bg: var(--c-blue-bg); --c-border: var(--c-blue-border); --c-solid: var(--c-blue-solid); }
.c-cyan { --c-fg: var(--c-cyan-fg); --c-bg: var(--c-cyan-bg); --c-border: var(--c-cyan-border); --c-solid: var(--c-cyan-solid); }
.c-violet { --c-fg: var(--c-violet-fg); --c-bg: var(--c-violet-bg); --c-border: var(--c-violet-border); --c-solid: var(--c-violet-solid); }
.c-rose { --c-fg: var(--c-rose-fg); --c-bg: var(--c-rose-bg); --c-border: var(--c-rose-border); --c-solid: var(--c-rose-solid); }
.c-amber { --c-fg: var(--c-amber-fg); --c-bg: var(--c-amber-bg); --c-border: var(--c-amber-border); --c-solid: var(--c-amber-solid); }
.c-emerald { --c-fg: var(--c-emerald-fg); --c-bg: var(--c-emerald-bg); --c-border: var(--c-emerald-border); --c-solid: var(--c-emerald-solid); }
.c-slate { --c-fg: var(--c-slate-fg); --c-bg: var(--c-slate-bg); --c-border: var(--c-slate-border); --c-solid: var(--c-slate-solid); }
.c-signal { --c-fg: var(--c-signal-fg); --c-bg: var(--c-signal-bg); --c-border: var(--c-signal-border); --c-solid: var(--c-signal-solid); }
:is(div, section, article, span, button, li, td, th):is(.c-blue, .c-cyan, .c-violet, .c-rose, .c-amber, .c-emerald, .c-slate, .c-signal) {
  background: var(--c-bg);
  border-color: var(--c-border);
  color: var(--c-fg);
}
:is(rect, circle, ellipse, polygon, path):is(.c-blue, .c-cyan, .c-violet, .c-rose, .c-amber, .c-emerald, .c-slate, .c-signal) {
  fill: var(--c-bg);
  stroke: var(--c-border);
}
text:is(.c-blue, .c-cyan, .c-violet, .c-rose, .c-amber, .c-emerald, .c-slate, .c-signal) {
  fill: var(--c-fg);
}
.svg-box {
  fill: var(--c-bg, var(--color-panel-2));
  stroke: var(--c-border, var(--color-line-strong));
  stroke-width: 1.25;
  rx: 8;
}
.svg-title {
  fill: var(--c-fg, var(--color-fg));
  font: 600 13px/1.3 var(--font-sans);
}
.svg-sub {
  fill: var(--color-muted);
  font: 400 11px/1.3 var(--font-sans);
}
.svg-label {
  fill: var(--color-dim);
  font: 500 11px/1.3 var(--font-mono);
}
.svg-arrow, .svg-edge {
  fill: none;
  stroke: var(--c-solid, var(--color-line-strong));
  stroke-width: 1.5;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.svg-badge {
  fill: var(--c-bg, var(--color-panel-2));
  stroke: var(--c-border, var(--color-line));
  stroke-width: 1;
}
.canvas-card {
  background: var(--c-bg, var(--color-panel-2));
  border: 1px solid var(--c-border, var(--color-line));
  border-radius: 10px;
  padding: 10px 12px;
}
.canvas-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border-radius: 9999px;
  border: 1px solid var(--c-border, var(--color-line));
  background: var(--c-bg, var(--color-panel-2));
  color: var(--c-fg, var(--color-fg));
  padding: 2px 8px;
  font-size: 11px;
  font-weight: 500;
}
.canvas-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  border-radius: 7px;
  border: 1px solid var(--c-border, var(--color-line-strong));
  background: var(--c-bg, var(--color-panel-2));
  color: var(--c-fg, var(--color-fg));
  padding: 5px 10px;
  font: 500 12px/1.2 var(--font-sans);
  cursor: pointer;
  transition: opacity 150ms var(--ease-smooth), border-color 150ms var(--ease-smooth);
}
.canvas-btn:hover { opacity: 0.9; }
@media (prefers-reduced-motion: reduce) {
  *, *::before, *::after { animation-duration: 0.01ms !important; transition-duration: 0.01ms !important; }
}
`;

export function buildCanvasSrcDoc(opts: {
  html: string;
  css?: string;
  script?: string;
  token: string;
  theme: CanvasTheme;
  vars: Record<string, string>;
}): string {
  const varLines = Object.entries(opts.vars)
    .map(([k, v]) => `  ${k}: ${sanitizeInlineStyle(v)};`)
    .join('\n');
  const safeToken = JSON.stringify(opts.token);
  const bridgeScript = `(function(){'use strict';var TOKEN=${safeToken};var manual=false,lastH=0,raf=0;function post(payload){try{window.parent.postMessage(Object.assign({token:TOKEN},payload),'*');}catch(_e){}}function sendH(h){var n=Number(h);if(!isFinite(n))return;var clamped=Math.max(${CANVAS_MIN_HEIGHT},Math.min(${CANVAS_MAX_HEIGHT},Math.round(n)));if(clamped===lastH)return;lastH=clamped;post({type:'picus-canvas:resize',height:clamped});}function fit(){if(manual||!document.body)return;var h=Math.ceil(document.body.offsetHeight);if(h>=60&&Math.abs(h-lastH)>2)sendH(h);}function sched(){if(manual||raf)return;raf=requestAnimationFrame(function(){raf=0;fit();});}window.addEventListener('message',function(ev){var d=ev&&ev.data;if(!d||typeof d!=='object'||d.token!==TOKEN||d.type!=='picus-canvas:theme')return;if(d.theme==='light'||d.theme==='dark'){document.documentElement.setAttribute('data-theme',d.theme);}if(d.vars&&typeof d.vars==='object'){var r=document.documentElement.style;Object.keys(d.vars).forEach(function(k){if(k.indexOf('--')===0&&typeof d.vars[k]==='string')r.setProperty(k,d.vars[k]);});}});Object.defineProperty(window,'picusCanvas',{value:Object.freeze({resize:function(h){manual=true;sendH(h);},ask:function(text){if(typeof navigator!=='undefined'&&navigator.userActivation&&!navigator.userActivation.isActive)return;if(typeof text!=='string')return;var trimmed=text.trim();if(!trimmed)return;post({type:'picus-canvas:ask',text:trimmed.slice(0,${CANVAS_ASK_MAX_LEN})});}}),writable:false,configurable:false});if(typeof ResizeObserver==='function'&&document.body){new ResizeObserver(sched).observe(document.body);}window.addEventListener('DOMContentLoaded',sched);window.addEventListener('load',sched);setTimeout(sched,0);})();`;
  const userCssBlock = opts.css?.trim() ? `<style>${sanitizeInlineStyle(opts.css)}</style>` : '';
  const userScriptBlock = opts.script?.trim()
    ? `<script>(function(){'use strict';try{\n${sanitizeInlineScript(opts.script)}\n}catch(_e){}})();</script>`
    : '';

  return [
    '<!doctype html>',
    `<html lang="zh-CN" data-theme="${opts.theme}">`,
    '<head>',
    '<meta charset="utf-8">',
    `<meta http-equiv="Content-Security-Policy" content="${CANVAS_CSP}">`,
    `<style>:root {\n${varLines}\n}\n${SEMANTIC_CANVAS_CSS}</style>`,
    userCssBlock,
    '</head>',
    '<body>',
    opts.html,
    `<script>${bridgeScript}</script>`,
    userScriptBlock,
    '</body>',
    '</html>',
  ]
    .filter(Boolean)
    .join('\n');
}

function createCanvasToken(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `picus-${Math.random().toString(36).slice(2)}-${Date.now().toString(36)}`;
}

export function parseCanvasAskText(data: unknown, token: string): string | null {
  if (!isObject(data) || data.token !== token || data.type !== 'picus-canvas:ask') {
    return null;
  }
  if (typeof data.text !== 'string') return null;
  const text = data.text.trim().slice(0, CANVAS_ASK_MAX_LEN);
  return text || null;
}

export function CanvasAskConfirmBar({
  prompt,
  onConfirm,
  onDismiss,
}: {
  prompt: string;
  onConfirm: () => void;
  onDismiss: () => void;
}) {
  const { t } = useTranslation('assistant');
  return (
    <div
      role="region"
      aria-label={t('a2ui.interactive.canvasAskConfirmTitle', { defaultValue: '画布追问确认' })}
      className="flex flex-wrap items-center justify-between gap-2 border-t border-line bg-panel-2/70 px-3.5 py-2 text-xs"
    >
      <div className="flex min-w-0 flex-1 items-baseline gap-1.5">
        <span className="shrink-0 font-medium text-muted">
          {t('a2ui.interactive.canvasAskConfirmLabel', { defaultValue: '确认发送以下追问？' })}
        </span>
        <span className="min-w-0 truncate font-medium text-fg" title={prompt}>
          {prompt}
        </span>
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          onClick={onDismiss}
          className="rounded-md border border-line bg-panel px-2.5 py-1 text-xs font-medium text-muted transition-colors hover:border-line-strong hover:text-fg"
        >
          {t('a2ui.interactive.canvasAskDismiss', { defaultValue: '取消' })}
        </button>
        <button
          type="button"
          onClick={onConfirm}
          className="rounded-md border border-accent/40 bg-accent-soft px-2.5 py-1 text-xs font-medium text-accent-text transition-opacity hover:opacity-90"
        >
          {t('a2ui.interactive.canvasAskSend', { defaultValue: '确认发送' })}
        </button>
      </div>
    </div>
  );
}

export function canvasIframeClassName(hasMeasured: boolean): string {
  return hasMeasured
    ? 'block w-full border-0 bg-transparent transition-[height] duration-[var(--motion-layout,280ms)] ease-[var(--ease-smooth)]'
    : 'block w-full border-0 bg-transparent';
}

export interface VisualCanvasProps {
  componentId: string;
  title: string;
  subtitle?: string;
  height?: number;
  html: string;
  css?: string;
  script?: string;
  caption?: string;
}

export function VisualCanvasView({
  componentId,
  title,
  subtitle,
  height,
  html,
  css,
  script,
  caption,
}: VisualCanvasProps) {
  const { t } = useTranslation('assistant');
  const { onAction, historical } = useA2uiReply();
  const source = useSource(componentId);
  const sourceCtx = useContext(SourceContext);
  const snapshots = useContext(EvidenceContext);

  const safe = useMemo(() => isSafeCanvasSpec({ html, css, script }), [html, css, script]);
  const [token] = useState(createCanvasToken);
  const [frameHeight, setFrameHeight] = useState(() => clampCanvasHeight(height));
  const [hasMeasured, setHasMeasured] = useState(false);
  const [pendingAsk, setPendingAsk] = useState<string | null>(null);
  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const frameReadyRef = useRef(false);
  const initializedSpecRef = useRef<string | null>(null);
  const hasMeasuredRef = useRef(false);
  const measureRafRef = useRef(0);
  const lastAskAt = useRef(0);
  const useSrcDocFallback = typeof window !== 'undefined' && window.location.protocol === 'file:';
  const specKey = `${token}:${html}\0${css ?? ''}\0${script ?? ''}`;

  useEffect(() => {
    setFrameHeight(clampCanvasHeight(height));
  }, [height]);

  useEffect(() => {
    hasMeasuredRef.current = false;
    setHasMeasured(false);
    return () => {
      if (measureRafRef.current && typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(measureRafRef.current);
        measureRafRef.current = 0;
      }
    };
  }, [specKey]);

  useEffect(() => {
    setPendingAsk(null);
  }, [componentId, html, historical]);

  const initialTheme = useMemo(() => readHostCanvasTheme(), []);

  const srcDoc = useMemo(() => {
    if (!safe || !useSrcDocFallback) return '';
    return buildCanvasSrcDoc({
      html,
      css,
      script,
      token,
      theme: initialTheme.theme,
      vars: initialTheme.vars,
    });
  }, [safe, useSrcDocFallback, html, css, script, token, initialTheme]);

  const pushInit = () => {
    const target = iframeRef.current?.contentWindow;
    if (!target || !safe || useSrcDocFallback || initializedSpecRef.current === specKey) return;
    initializedSpecRef.current = specKey;
    const { theme, vars } = readHostCanvasTheme();
    target.postMessage(
      {
        type: 'picus-canvas:init',
        token,
        html,
        css: css ?? '',
        semanticCss: SEMANTIC_CANVAS_CSS,
        script: script ?? '',
        theme,
        vars,
      },
      '*',
    );
  };

  // Re-initialize sandbox content whenever the spec changes after the frame is ready.
  useEffect(() => {
    if (!frameReadyRef.current || !safe || useSrcDocFallback) return;
    pushInit();
  }, [safe, useSrcDocFallback, token, html, css, script]);

  // Sync dark/light theme changes into the sandboxed iframe without resetting canvas state.
  const syncTheme = () => {
    const target = iframeRef.current?.contentWindow;
    if (!target) return;
    const { theme, vars } = readHostCanvasTheme();
    target.postMessage({ type: 'picus-canvas:theme', token, theme, vars }, '*');
  };

  const handleFrameLoad = () => {
    frameReadyRef.current = true;
    if (useSrcDocFallback) {
      syncTheme();
    } else {
      pushInit();
    }
  };

  useEffect(() => {
    if (!safe || typeof document === 'undefined' || typeof MutationObserver === 'undefined') return;
    const observer = new MutationObserver(syncTheme);
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'class'] });
    return () => observer.disconnect();
  }, [safe, token]);

  // Handle verified resize and rate-limited ask messages from this iframe instance only.
  // Ask requests are staged in a host-side confirmation bar rather than auto-submitting,
  // preventing indirect prompt injection inside a canvas from auto-driving the session.
  useEffect(() => {
    if (!safe || typeof window === 'undefined') return;
    const onMessage = (event: MessageEvent) => {
      const frameWindow = iframeRef.current?.contentWindow;
      if (!frameWindow || event.source !== frameWindow) return;
      if (!isObject(event.data)) return;

      if (event.data.type === 'picus-canvas:ready' && !useSrcDocFallback) {
        frameReadyRef.current = true;
        pushInit();
        return;
      }

      if (event.data.token !== token) return;

      if (event.data.type === 'picus-canvas:resize') {
        const next = clampCanvasHeight(event.data.height);
        setFrameHeight(prev => (prev === next ? prev : next));
        if (!hasMeasuredRef.current) {
          hasMeasuredRef.current = true;
          if (typeof requestAnimationFrame === 'function') {
            if (measureRafRef.current && typeof cancelAnimationFrame === 'function') {
              cancelAnimationFrame(measureRafRef.current);
            }
            measureRafRef.current = requestAnimationFrame(() => {
              measureRafRef.current = requestAnimationFrame(() => {
                measureRafRef.current = 0;
                setHasMeasured(true);
              });
            });
          } else {
            setHasMeasured(true);
          }
        }
        return;
      }

      const text = parseCanvasAskText(event.data, token);
      if (text) {
        if (historical || !onAction) return;
        const now = Date.now();
        if (now - lastAskAt.current < CANVAS_ASK_COOLDOWN_MS) return;
        lastAskAt.current = now;
        setPendingAsk(text);
      }
    };
    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [safe, useSrcDocFallback, token, historical, onAction, html, css, script]);

  const confirmPendingAsk = () => {
    if (!pendingAsk || historical || !onAction) return;
    const text = pendingAsk;
    setPendingAsk(null);
    const evidence = [...snapshots].map(([cid, snap]) => ({
      component_id: sourceCtx?.originals.get(cid) ?? cid,
      start: snap.start,
      end: snap.end,
      source: snap.source,
    }));
    onAction(
      actionMessage({
        name: 'canvas_ask',
        label: text,
        context: { prompt: text, title },
        ...(source && { source: { ...source, evidence } }),
      }),
    );
  };

  const dismissPendingAsk = () => {
    setPendingAsk(null);
  };

  if (!safe) {
    return (
      <figure className="m-0 overflow-hidden picus-a2ui-card">
        <div role="alert" className="flex items-start gap-2.5 px-3.5 py-3 text-xs text-warn">
          <ShieldAlert size={15} aria-hidden className="mt-0.5 shrink-0" />
          <div className="flex min-w-0 flex-col gap-0.5">
            <span className="font-medium text-fg">{title}</span>
            <span className="text-muted">{t('a2ui.interactive.canvasBlocked', { defaultValue: '该示意画布包含受限指令或外链，已被沙箱安全策略拦截。' })}</span>
          </div>
        </div>
      </figure>
    );
  }

  return (
    <figure className="m-0 min-w-0 overflow-hidden picus-a2ui-card picus-a2ui-card--elevated">
      <figcaption className="flex min-h-10 flex-wrap items-center justify-between gap-2 border-b border-line px-3.5 py-2.5">
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="text-[13px] font-semibold leading-5 text-fg [overflow-wrap:anywhere]">{title}</span>
          {subtitle && <span className="text-xs leading-4 text-muted [overflow-wrap:anywhere]">{subtitle}</span>}
        </div>
        <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-line bg-panel-2/75 px-2 py-0.5 text-[11px] font-medium text-muted">
          <Sparkles size={11} aria-hidden className="text-accent-fg" />
          {t('a2ui.interactive.canvasBadge', { defaultValue: 'AI 示意画布' })}
        </span>
      </figcaption>
      <div className="relative bg-panel/40">
        <iframe
          ref={iframeRef}
          sandbox="allow-scripts"
          referrerPolicy="no-referrer"
          src={useSrcDocFallback ? undefined : '/canvas-sandbox.html'}
          srcDoc={useSrcDocFallback ? srcDoc : undefined}
          title={title}
          onLoad={handleFrameLoad}
          style={{ height: `${frameHeight}px` }}
          className={canvasIframeClassName(hasMeasured)}
        />
      </div>
      {pendingAsk && !historical && onAction && (
        <CanvasAskConfirmBar prompt={pendingAsk} onConfirm={confirmPendingAsk} onDismiss={dismissPendingAsk} />
      )}
      {caption && (
        <div className="border-t border-line bg-panel-2/35 px-3.5 py-2 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
          {caption}
        </div>
      )}
    </figure>
  );
}
