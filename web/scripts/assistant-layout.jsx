// Open /scripts/assistant-layout.html in Vite. The default run checks both themes.
// For a screenshot use ?case=ranking|mixed|lines&width=800&theme=dark.
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { SurfaceHost } from '../src/genui/host';
import { consoleViews } from '../src/app/genui/views';
import { A2uiReplyContext } from '../src/genui/context';
import { ShownUi } from '../src/genui/ShownUi';
import { TooltipProvider } from '../src/ui/Tooltip';
import { i18n } from '../src/i18n';
import '../src/styles.css';
import '../src/pages/assistant/assistant.css';
import fixture from '../../server/internal/assistant/testdata/reading.json';

const ids = ['requests', 'latency'];
const start = 1797900000;
const samples = {
  ranking: fixture.display,
  mixed: { components: [
    { id: 'root', component: 'Summary', title: '集群性能', children: ['cpu', 'memory', 'table'] },
    { id: 'cpu', component: 'Stat', label: 'CPU', value: '86', unit: '%' },
    { id: 'memory', component: 'Stat', label: '内存', value: '72', unit: '%' },
    { id: 'table', component: 'Table', columns: ['服务', '状态', 'RPS', '错误率'],
      rows: [['gateway', 'degraded', 200, '2.40%'], ['checkout', 'degraded', 212, '1.70%'], ['orders', 'ok', 224, '0.40%']] },
  ] },
  lines: {
    components: [{ id: 'root', component: 'Grid', children: ids }, ...ids.map((id, i) => ({
      id, component: 'Chart', kind: 'line', title: i ? '延迟趋势' : '请求趋势',
      query: id, range: '15m', unit: i ? 'ms' : '/s',
    }))],
    presentation: { version: 1, snapshots: Object.fromEntries(ids.map((query, i) => [query, {
      start, end: start + 900, query, source: '合成演练',
      items: [{ labels: { service: 'gateway' }, points: Array.from({ length: 16 }, (_, n) =>
        [(start + n * 60) * 1000, Math.round(100 + 50 * Math.sin((n + 7 + i) / 2))]) }],
    }])) },
  },
};

const client = new QueryClient({ defaultOptions: { queries: { enabled: false, retry: false } } });
const root = createRoot(document.getElementById('root'));
let selected;
const reply = { messageId: 1, timezone: 'Asia/Shanghai', onSelect: item => { selected = item?.ref; } };
const frame = () => new Promise(resolve => requestAnimationFrame(resolve));

async function verify(name, width, theme) {
  const label = [name, width, theme].join('-');
  document.documentElement.dataset.theme = theme;
  const step = { id: 7, seq: 1, kind: 'tool', name: 'show_ui', status: 'ok', arguments: samples[name] };
  root.render(<MemoryRouter><TooltipProvider><QueryClientProvider client={client}>
    <SurfaceHost.Provider value={consoleViews}><A2uiReplyContext.Provider value={reply}>
      <div key={label} id={label} style={{ width }} className="assistant-chat" data-variant={width < 420 ? 'panel' : 'page'}>
        <div className="assistant-reply"><ShownUi steps={[step]} /></div>
      </div>
    </A2uiReplyContext.Provider></SurfaceHost.Provider>
  </QueryClientProvider></TooltipProvider></MemoryRouter>);
  const selector = name === 'lines' ? 'canvas' : name === 'mixed' ? '[data-tile]' : 'li';
  const begin = performance.now();
  while (document.querySelectorAll('#' + label + ' ' + selector).length < 2) {
    if (performance.now() - begin > 15000) throw Error(label + ' did not render');
    await frame();
  }
  await document.fonts.ready;
  await frame();
  const box = document.getElementById(label);
  if (box.scrollWidth > box.clientWidth) throw Error(label + ' overflow');
  if (name === 'ranking') {
    if (box.querySelector('table') || box.innerText.split('[E2]').length !== 2) throw Error(label + ' duplicate');
    const toggle = box.querySelector('button[aria-expanded="false"]');
    toggle.click();
    await frame();
    if (box.querySelectorAll('tbody tr').length !== 2 || !box.innerText.includes('RPS')) throw Error(label + ' lost rows');
    const sort = [...box.querySelectorAll('th button')].find(button => button.textContent.includes('RPS'));
    const rows = fixture.display.components.find(node => node.component === 'Table').rows;
    for (let i = 0; i < 2; i++) {
      sort.click();
      await frame();
      if (box.querySelector('tbody tr').innerText.includes(rows[1][0])) break;
    }
    selected = undefined;
    box.querySelector('tbody tr [role="checkbox"], tbody tr input[type="checkbox"]').click();
    await frame();
    if (selected?.step_id !== 7 || selected.component_id !== 'table' || selected.rows.join() !== '1') throw Error(label + ' stale selection');
    toggle.click();
    await frame();
  } else {
    const [a, b] = [...box.querySelectorAll(selector)].map(node => node.getBoundingClientRect());
    if ((Math.abs(a.y - b.y) < 1) !== (name === 'mixed' || width >= 784)) throw Error(label + ' layout');
    if (name === 'mixed' && box.querySelector('table').getBoundingClientRect().top < a.bottom) throw Error(label + ' overlap');
  }
}

await i18n.changeLanguage('zh-CN');
const params = new URLSearchParams(location.search);
const options = (key, choices) => choices.filter(value => !params.has(key) || String(value) === params.get(key));
let checks = 0;
for (const theme of options('theme', ['dark', 'light'])) {
  for (const name of options('case', Object.keys(samples))) {
    for (const width of options('width', [360, 744, 800, 976, 1040])) {
      await verify(name, width, theme);
      checks++;
    }
  }
}
if (!checks) throw Error('Unknown layout sample');
document.title = 'PASS · ' + checks;
