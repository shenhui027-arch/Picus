import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { describe, expect, it } from 'vitest';
import assistantZh from '../locales/zh-CN/assistant.json';
import { fullCatalog } from './basicCatalog';
import { uiText } from './format';
import { prepareSurface } from './surface';
import {
  buildCanvasSrcDoc,
  CANVAS_CSP,
  CANVAS_MAX_CSS_BYTES,
  CANVAS_MAX_HTML_BYTES,
  CANVAS_MAX_SCRIPT_BYTES,
  CanvasAskConfirmBar,
  canvasIframeClassName,
  clampCanvasHeight,
  isSafeCanvasSpec,
  parseCanvasAskText,
  readHostCanvasTheme,
  VisualCanvasView,
} from './VisualCanvasView';

describe('VisualCanvas security validator', () => {
  it('accepts clean self-contained HTML, CSS, SVG, and controlled script', () => {
    expect(
      isSafeCanvasSpec({
        html: '<div class="canvas-card c-blue"><svg viewBox="0 0 200 80"><rect class="svg-box c-cyan" x="10" y="10" width="80" height="40"/><text class="svg-title" x="20" y="34">Gateway</text></svg></div>',
        css: '.stage { display: flex; gap: 12px; }',
        script: '/* interactive toggle */ var el = document.querySelector(".canvas-card"); if (el && window.picusCanvas) { window.picusCanvas.resize(260); }',
      }),
    ).toBe(true);
  });

  it('enforces per-field structural security across html, css, and script without false-positiving text labels or comments', () => {
    const htmlBad = [
      '<SCRIPT>alert(1)</script>',
      '<iframe src="x"></iframe>',
      '<object data="x"></object>',
      '<embed src="x">',
      '<link rel="stylesheet">',
      '<meta http-equiv="refresh">',
      '<base href="/">',
      '<img src="http://example.com/a.png"/>',
      '<a href="HTTPS://example.com">x</a>',
      '<img src="//cdn.example.com/a.png"/>',
      '<a href="javascript:alert(1)">x</a>',
      '<svg xmlns="http://www.w3.org/2000/svg.evil.com"></svg>',
      '<div style="background:url(x)"></div>',
      '<svg><path marker-end="url(#ok)" style="background:url(/api/x)"/></svg>',
      '<style>@import "evil.css";</style>',
      '<button onclick="fetch(\'/api\')">go</button>',
      '<button onclick="parent.postMessage(1)">go</button>',
    ];
    for (const sample of htmlBad) {
      expect(isSafeCanvasSpec({ html: sample }), `html:${sample}`).toBe(false);
    }

    const cssBad = [
      '@IMPORT "evil.css";',
      'body { background: url(data:image/svg+xml,foo); }',
      'body { background: url(http://example.com/a.png); }',
      'body { background: url(//cdn.example.com/a.png); }',
      'div { width: expression(alert(1)); }',
    ];
    for (const sample of cssBad) {
      expect(isSafeCanvasSpec({ html: '<div>ok</div>', css: sample }), `css:${sample}`).toBe(false);
    }

    const scriptBad = [
      'fetch("/api")',
      'new XMLHttpRequest()',
      'new WebSocket("ws://x")',
      'new EventSource("/ev")',
      'navigator.sendBeacon("/x")',
      'import("mod")',
      'document.cookie',
      'localStorage.getItem("k")',
      'sessionStorage.clear()',
      'indexedDB.open("db")',
      'window.parent.postMessage(1)',
      'window.top.location',
      'parent.postMessage(1)',
      'top.location = "/"',
      'eval("1")',
      'new Function("return 1")()',
      'const u = "//localhost/api";',
      'const u = "http://www.w3.org/2000/svg.evil.com";',
    ];
    for (const sample of scriptBad) {
      expect(isSafeCanvasSpec({ html: '<div>ok</div>', script: sample }), `script:${sample}`).toBe(false);
    }

    // Safe HTML text labels (parent.service, top.latency), SVG xmlns, url(#id), JS comments, and function() callbacks pass.
    expect(
      isSafeCanvasSpec({
        html: '<svg xmlns="http://www.w3.org/2000/svg"><defs><marker id="ah-1"/><linearGradient id="g_1"/></defs><path marker-end="url(#ah-1)" fill="url(\'#g_1\')"/><text>parent.service -> top.latency (http://order-api)</text></svg>',
        css: '/* @import url(ignored) */ .a { clip-path: url("#clip:1"); }',
        script: '// toggle normal vs blocked (parent.top fetch())\nconst myParent = document.getElementById("b");\nconst NS = "http://www.w3.org/2000/svg";\nif (myParent) myParent.addEventListener("click", function() { window.picusCanvas.resize(260); });',
      }),
    ).toBe(true);
  });

  it('rejects empty HTML and payloads exceeding UTF-8 byte limits', () => {
    expect(isSafeCanvasSpec({ html: '   ' })).toBe(false);
    expect(isSafeCanvasSpec({ html: 'a'.repeat(CANVAS_MAX_HTML_BYTES + 1) })).toBe(false);
    expect(isSafeCanvasSpec({ html: '<div>ok</div>', css: 'a'.repeat(CANVAS_MAX_CSS_BYTES + 1) })).toBe(false);
    expect(isSafeCanvasSpec({ html: '<div>ok</div>', script: 'a'.repeat(CANVAS_MAX_SCRIPT_BYTES + 1) })).toBe(false);
    // Multi-byte UTF-8 characters (3 bytes each in UTF-8) must obey byte limits
    expect(isSafeCanvasSpec({ html: '测'.repeat(4001) })).toBe(false);
  });
});

describe('VisualCanvas rendering, CSP, sandbox, and surface contract', () => {
  it('builds srcDoc with strict CSP, theme variables, semantic classes, and nonce-guarded bridge', () => {
    const doc = buildCanvasSrcDoc({
      html: '<div class="c-emerald">Healthy</div>',
      css: '.box { padding: 8px; }',
      script: 'window.picusCanvas.resize(360);',
      token: 'nonce-123',
      theme: 'dark',
      vars: { '--color-fg': '#f3f4f6', '--color-accent-fg': '#cefa46' },
    });

    expect(doc).toContain(`content="${CANVAS_CSP}"`);
    expect(CANVAS_CSP).toContain("base-uri 'none';");
    expect(CANVAS_CSP).toContain("form-action 'none';");
    expect(doc).toContain('navigator.userActivation');
    expect(doc).toContain('data-theme="dark"');
    expect(doc).toContain('--color-fg: #f3f4f6;');
    expect(doc).toContain('--color-accent-fg: #cefa46;');
    expect(doc).toContain('.c-blue');
    expect(doc).toContain('.c-cyan');
    expect(doc).toContain('.c-violet');
    expect(doc).toContain('.c-rose');
    expect(doc).toContain('.c-amber');
    expect(doc).toContain('.c-emerald');
    expect(doc).toContain('.c-slate');
    expect(doc).toContain('.c-signal');
    expect(doc).toContain('.svg-box');
    expect(doc).toContain('window.picusCanvas');
    expect(doc).toContain('"nonce-123"');
    expect(doc).toContain('<div class="c-emerald">Healthy</div>');

    // Escapes closing style/script tags as defense-in-depth
    const escaped = buildCanvasSrcDoc({
      html: '<div>ok</div>',
      css: 'body { color: red; }</style><div>break</div>',
      script: 'var a = "</script>";',
      token: 't1',
      theme: 'light',
      vars: {},
    });
    expect(escaped).not.toContain('</style><div>break</div>');
    expect(escaped).not.toContain('"</script>"');
  });

  it('renders strictly sandboxed iframe without allow-same-origin and blocks unsafe specs', () => {
    expect(clampCanvasHeight(undefined)).toBe(320);
    expect(clampCanvasHeight(50)).toBe(120);
    expect(clampCanvasHeight(999)).toBe(640);

    const i18n = createInstance();
    void i18n.init({ lng: 'zh-CN', ns: ['assistant'], defaultNS: 'assistant', resources: { 'zh-CN': { assistant: assistantZh } }, initAsync: false });

    const safeHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <VisualCanvasView
          componentId="vc-1"
          title="连接池阻塞机理"
          subtitle="请求排队示意"
          height={280}
          html='<div class="canvas-card c-blue">Pool</div>'
          caption="示意动画用于辅助理解连接耗尽过程"
        />
      </I18nextProvider>,
    );
    expect(safeHtml).toContain('连接池阻塞机理');
    expect(safeHtml).toContain('AI 示意画布');
    expect(safeHtml).toContain('sandbox="allow-scripts"');
    expect(safeHtml).not.toContain('allow-same-origin');
    expect(safeHtml).toContain('height:280px');
    expect(safeHtml).not.toContain('transition-[height]');
    expect(safeHtml).toContain('示意动画用于辅助理解连接耗尽过程');
    expect(canvasIframeClassName(false)).not.toContain('transition-[height]');
    expect(canvasIframeClassName(true)).toContain('transition-[height] duration-[var(--motion-layout,280ms)] ease-[var(--ease-smooth)]');

    const blockedHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <VisualCanvasView
          componentId="vc-bad"
          title="Unsafe"
          html='<img src="https://evil.example/x.png" />'
        />
      </I18nextProvider>,
    );
    expect(blockedHtml).toContain('role="alert"');
    expect(blockedHtml).not.toContain('<iframe');

    const embeddedHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <VisualCanvasView
          componentId="vc-emb"
          title="连接池阻塞机理"
          subtitle="嵌入式画布副标题"
          height={240}
          html='<div class="canvas-card c-blue">Pool</div>'
          caption="底部图注"
          embedded
        />
      </I18nextProvider>,
    );
    expect(embeddedHtml).toContain('data-canvas-embedded="true"');
    expect(embeddedHtml).not.toContain('picus-a2ui-card');
    expect(embeddedHtml).not.toContain('<figcaption');
    expect(embeddedHtml).toContain('嵌入式画布副标题');
    expect(embeddedHtml).toContain('底部图注');
    expect(embeddedHtml).toContain('sandbox="allow-scripts"');
  });

  it('enforces VisualCanvas bounds and security rules in surface.ts and extracts clean uiText', () => {
    const validSpec = {
      id: 'root',
      component: 'VisualCanvas',
      title: 'TCP 三次握手',
      subtitle: '交互示意',
      height: 300,
      html: '<div class="canvas-card c-cyan">SYN -> SYN-ACK -> ACK</div>',
      caption: '状态转换图解',
    };
    const ok = prepareSurface({ components: [validSpec] }, fullCatalog);
    expect(ok).not.toBeNull();
    expect(ok!.partial).toBe(false);

    const badHeight = prepareSurface({ components: [{ ...validSpec, height: 80 }] }, fullCatalog);
    expect(badHeight).toBeNull();

    const badNetwork = prepareSurface(
      { components: [{ ...validSpec, script: 'fetch("/api/secret")' }] },
      fullCatalog,
    );
    expect(badNetwork).toBeNull();

    const text = uiText({ components: [validSpec] });
    expect(text).toBe('TCP 三次握手：交互示意：状态转换图解');
    expect(text).not.toContain('canvas-card');
  });

  it('gates picusCanvas.ask on navigator.userActivation and validates host confirmation flow', () => {
    const doc = buildCanvasSrcDoc({
      html: '<div>Canvas</div>',
      token: 'tok-abc',
      theme: 'dark',
      vars: {},
    });
    const match = doc.match(/<script>([\s\S]*?)<\/script>/);
    expect(match).not.toBeNull();
    const bridgeCode = match![1];

    const runBridge = (userActivation: { isActive: boolean } | undefined) => {
      const posted: unknown[] = [];
      const fakeWindow: Record<string, unknown> = {
        parent: { postMessage: (msg: unknown) => posted.push(msg) },
        addEventListener: () => {},
      };
      const fakeDoc = {
        documentElement: { setAttribute: () => {}, style: { setProperty: () => {} } },
        body: null,
      };
      const fn = new Function('window', 'document', 'navigator', 'setTimeout', 'requestAnimationFrame', bridgeCode);
      fn(fakeWindow, fakeDoc, { userActivation }, () => 0, () => 0);
      return { canvas: fakeWindow.picusCanvas as { ask: (t: string) => void }, posted };
    };

    // Indirect prompt injection without user activation must be dropped inside the iframe.
    const inactive = runBridge({ isActive: false });
    inactive.canvas.ask('auto-submitted injection');
    expect(inactive.posted).toHaveLength(0);

    // Real user gesture posts the ask request for host-side confirmation.
    const active = runBridge({ isActive: true });
    active.canvas.ask('  查看错误日志详情  ');
    expect(active.posted).toEqual([{ token: 'tok-abc', type: 'picus-canvas:ask', text: '查看错误日志详情' }]);

    // Graceful fallback when navigator.userActivation is unavailable (still gated by host confirmation bar).
    const unsupported = runBridge(undefined);
    unsupported.canvas.ask('查看指标趋势');
    expect(unsupported.posted).toEqual([{ token: 'tok-abc', type: 'picus-canvas:ask', text: '查看指标趋势' }]);

    // Host message parser validates token, type, and trims text.
    expect(parseCanvasAskText({ token: 'tok-abc', type: 'picus-canvas:ask', text: '  查看日志 ' }, 'tok-abc')).toBe('查看日志');
    expect(parseCanvasAskText({ token: 'wrong', type: 'picus-canvas:ask', text: '查看日志' }, 'tok-abc')).toBeNull();
    expect(parseCanvasAskText({ token: 'tok-abc', type: 'picus-canvas:resize', height: 200 }, 'tok-abc')).toBeNull();
    expect(parseCanvasAskText({ token: 'tok-abc', type: 'picus-canvas:ask', text: '   ' }, 'tok-abc')).toBeNull();

    // Host confirmation bar renders explicit send & dismiss controls.
    const i18n = createInstance();
    void i18n.init({ lng: 'zh-CN', ns: ['assistant'], defaultNS: 'assistant', resources: { 'zh-CN': { assistant: assistantZh } }, initAsync: false });
    const barHtml = renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <CanvasAskConfirmBar prompt="查看错误日志详情" onConfirm={() => {}} onDismiss={() => {}} />
      </I18nextProvider>,
    );
    expect(barHtml).toContain('查看错误日志详情');
    expect(barHtml).toContain('确认发送');
    expect(barHtml).toContain('取消');
  });

  it('keeps dark fallback tokens aligned with packages/ui palette.css', () => {
    const { theme, vars } = readHostCanvasTheme();
    expect(theme).toBe('dark');
    expect(vars['--color-field']).toBe('#0f1218');
    expect(vars['--color-fg']).toBe('#f1f5f9');
    expect(vars['--color-muted']).toBe('#b0bac9');
    expect(vars['--color-dim']).toBe('#94a3b8');
    expect(vars['--color-ok-soft']).toBe('#122a23');
    expect(vars['--color-ok-line']).toBe('#255241');
    expect(vars['--color-warn-soft']).toBe('#2e2414');
    expect(vars['--color-bad-soft']).toBe('#331920');
    expect(vars['--color-bad-line']).toBe('#682d39');
    expect(vars['--color-info-soft']).toBe('#15253d');
    expect(vars['--color-series-5']).toBe('#f5b841');
  });

  it('trims over-estimated SVG viewBox bottom whitespace safely in canvas-sandbox.html', () => {
    const sandboxPath = resolve(dirname(fileURLToPath(import.meta.url)), '../../public/canvas-sandbox.html');
    const sandboxHtml = readFileSync(sandboxPath, 'utf8');
    const match = sandboxHtml.match(/<script>([\s\S]*?)<\/script>/);
    expect(match).not.toBeNull();
    const sandboxCode = match![1];

    interface MockRect {
      attrs: Record<string, string>;
      inDefs?: boolean;
      bbox?: { height: number };
    }
    interface MockSvg {
      attrs: Record<string, string>;
      style?: { height?: string; aspectRatio?: string };
      bbox: { x: number; y: number; width: number; height: number };
      rects?: MockRect[];
    }
    const makeSvg = (spec: MockSvg) => {
      const attrs = { ...spec.attrs };
      const rects = (spec.rects ?? []).map(r => ({
        getAttribute: (name: string) => r.attrs[name] ?? null,
        closest: () => (r.inDefs ? {} : null),
        getBBox: () => r.bbox ?? { height: 0 },
      }));
      return {
        attrs,
        style: spec.style ?? {},
        getAttribute: (name: string) => attrs[name] ?? null,
        setAttribute: (name: string, val: string) => {
          attrs[name] = val;
        },
        getBBox: () => spec.bbox,
        querySelectorAll: (sel: string) => (sel === 'rect' ? rects : []),
      };
    };

    const oversized = makeSvg({
      attrs: { viewBox: '0 0 600 400' },
      bbox: { x: 10, y: 12, width: 520, height: 180 },
      rects: [{ attrs: { height: '60' } }],
    });
    const shiftedOrigin = makeSvg({
      attrs: { viewBox: '0 -20 400 320' },
      bbox: { x: 0, y: 0, width: 300, height: 100 },
    });
    const tight = makeSvg({
      attrs: { viewBox: '0 0 600 220' },
      bbox: { x: 10, y: 10, width: 500, height: 180 },
    });
    const withBgRect = makeSvg({
      attrs: { viewBox: '0 0 600 400' },
      bbox: { x: 0, y: 10, width: 500, height: 160 },
      rects: [{ attrs: { height: '360' } }],
    });
    const withPercentBgRect = makeSvg({
      attrs: { viewBox: '0 0 600 400' },
      bbox: { x: 0, y: 10, width: 500, height: 160 },
      rects: [{ attrs: { height: '100%' } }],
    });
    const withFixedAttr = makeSvg({
      attrs: { viewBox: '0 0 600 400', height: '320' },
      bbox: { x: 10, y: 10, width: 500, height: 150 },
    });
    const withFixedStyle = makeSvg({
      attrs: { viewBox: '0 0 600 400' },
      style: { height: '240px' },
      bbox: { x: 10, y: 10, width: 500, height: 150 },
    });
    const tiny = makeSvg({
      attrs: { viewBox: '0 0 600 400' },
      bbox: { x: 10, y: 10, width: 20, height: 16 },
    });

    const svgs = [oversized, shiftedOrigin, tight, withBgRect, withPercentBgRect, withFixedAttr, withFixedStyle, tiny];
    let messageHandler: ((ev: { source: unknown; data: unknown }) => void) | undefined;
    const parent = { postMessage: () => {} };
    const fakeWindow = {
      parent,
      addEventListener: (type: string, fn: (ev: { source: unknown; data: unknown }) => void) => {
        if (type === 'message') messageHandler = fn;
      },
    };
    const rootEl = {
      innerHTML: '',
      scrollHeight: 200,
      getBoundingClientRect: () => ({ height: 200 }),
      querySelectorAll: (sel: string) => (sel === 'svg' ? svgs : []),
    };
    const fakeDoc = {
      documentElement: { setAttribute: () => {}, style: { setProperty: () => {} } },
      body: { appendChild: () => {} },
      getElementById: (id: string) => (id === 'picus-canvas-root' ? rootEl : { textContent: '' }),
      addEventListener: () => {},
      createElement: () => ({ id: '', textContent: '' }),
    };

    const run = new Function(
      'window',
      'document',
      'navigator',
      'getComputedStyle',
      'setTimeout',
      'requestAnimationFrame',
      sandboxCode,
    );
    run(fakeWindow, fakeDoc, {}, () => ({ paddingTop: '0', paddingBottom: '0' }), () => 0, () => 0);

    expect(messageHandler).toBeTypeOf('function');
    messageHandler!({
      source: parent,
      data: { type: 'picus-canvas:init', token: 'tok-1', html: '<svg></svg>', css: '', semanticCss: '', script: '', theme: 'dark', vars: {} },
    });

    // Math.ceil(12 + 180 + 16 - 0) = 208
    expect(oversized.attrs.viewBox).toBe('0 0 600 208');
    // Math.ceil(0 + 100 + 16 - (-20)) = 136
    expect(shiftedOrigin.attrs.viewBox).toBe('0 -20 400 136');
    // Untouched cases
    expect(tight.attrs.viewBox).toBe('0 0 600 220');
    expect(withBgRect.attrs.viewBox).toBe('0 0 600 400');
    expect(withPercentBgRect.attrs.viewBox).toBe('0 0 600 400');
    expect(withFixedAttr.attrs.viewBox).toBe('0 0 600 400');
    expect(withFixedStyle.attrs.viewBox).toBe('0 0 600 400');
    expect(tiny.attrs.viewBox).toBe('0 0 600 400');
  });
});
