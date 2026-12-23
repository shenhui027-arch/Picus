import { describe, expect, it } from 'vitest';
import { actionMessage, catalogId, componentNames, mediaAllowed, modalTriggers, parseAction, surfaceMessages, uiArgs, uiText } from './format';

const card = {
  components: [{ id: 'root', component: 'Stat', label: '错误率', value: 2.3, unit: '%' }],
  data: { a: 1 },
};

describe('uiArgs', () => {
  it('takes the arguments of a show_ui call', () => {
    expect(uiArgs(card)).toEqual(card);
    expect(uiArgs({ components: card.components, data: [1] })).toEqual({ components: card.components, data: undefined });
  });

  it('refuses what is not an interface', () => {
    expect(uiArgs(null)).toBeNull();
    expect(uiArgs('{"components":[]}')).toBeNull();
    expect(uiArgs({ components: [] })).toBeNull();
    expect(uiArgs({ components: [1] })).toBeNull();
  });
});

describe('surfaceMessages', () => {
  it('draws one surface of the console catalog with its components and data', () => {
    const messages = surfaceMessages(uiArgs(card)!);
    expect(messages.map(m => Object.keys(m).find(k => k !== 'version'))).toEqual(['createSurface', 'updateComponents', 'updateDataModel']);
    expect(messages.every(m => m.version === '1.0')).toBe(true);
    expect(messages[0].createSurface).toEqual({ surfaceId: 'ui', catalogId });
    expect(surfaceMessages({ components: card.components })).toHaveLength(2);
  });

  it('updates a live parent and a new child, leaving earlier charts and identical confirmations alone', () => {
    const root = { id: 'root', component: 'Column', children: ['chart'] };
    const chart = { id: 'chart', component: 'Sparkline', values: [1, 2, 3] };
    const first = { components: [root, chart] };
    const parent = { ...root, children: ['chart', 'summary'] };
    const summary = { id: 'summary', component: 'Text', text: 'Summary' };
    const second = { components: [parent, { ...chart }, summary] };
    expect(surfaceMessages(second, first)).toEqual([
      { version: '1.0', updateComponents: { surfaceId: 'ui', components: [parent, summary] } },
    ]);
    expect(surfaceMessages(second, second)).toEqual([]);
    expect(surfaceMessages({ ...second, data: card.data }, second)).toEqual([
      { version: '1.0', updateDataModel: { surfaceId: 'ui', value: card.data } },
    ]);
  });

  it('lists the components used and the buttons that only open a modal', () => {
    expect(componentNames(uiArgs(card)!)).toEqual(['Stat']);
    expect([...modalTriggers({ components: [{ id: 'root', component: 'Modal', trigger: 'b', content: 't' }] })]).toEqual(['b']);
  });
});

describe('mediaAllowed', () => {
  const one = (component: string, url: unknown) => ({ components: [{ id: 'root', component, url }] });
  it('takes paths on the site and embedded pictures only', () => {
    expect(mediaAllowed(one('Image', '/api/v1/knowledge/files/1'))).toBe(true);
    expect(mediaAllowed(one('Image', 'data:image/png;base64,AA=='))).toBe(true);
    expect(mediaAllowed(one('Image', 'https://evil.example/x.png'))).toBe(false);
    expect(mediaAllowed(one('Video', '//evil.example/x.mp4'))).toBe(false);
    expect(mediaAllowed({ components: [{ component: 'Video', url: '/clip', posterUrl: '//evil.example/x' }] })).toBe(false);
    expect(mediaAllowed(one('Video', 'data:image/png;base64,AA=='))).toBe(false);
    expect(mediaAllowed(one('AudioPlayer', { '@path': '/u' }))).toBe(false);
  });
});

describe('uiText', () => {
  it('keeps missing readings distinct from zero and avoids duplicate units', () => {
    expect(uiText({ components: [
      { component: 'Stat', label: 'A', value: '0%', unit: '%' },
      { component: 'Stat', label: 'B', value: ' ', unit: 'ms' },
      { component: 'KeyValue', items: [{ label: 'C', value: null }] },
      { component: 'Table', columns: ['D', 'E'], rows: [[null, false]] },
    ] })).toBe('A: 0.00%\n\nB: —\n\n- C: —\n\nD\tE\n—\tfalse');
  });
  it('matches the visible ranking, scales ratios once and does not rescale existing percentages', () => {
    expect(uiText({ components: [
      { component: 'BarList', unit: 'ratio', limit: 2, items: [{ label: 'A', value: 0.01 }, { label: 'B', value: 0.29 }, { label: 'C', value: 0.75 }] },
      { component: 'Stat', label: 'D', value: '29%', unit: 'ratio' },
      { component: 'Stat', label: 'E', value: 0, unit: 'pct' },
    ] })).toBe('- C: 75.00%\n- B: 29.00%\n\nD: 29.00%\n\nE: 0.00%');
  });
  it('formats only standalone percentage cells and leaves comparisons and evidence intact', () => {
    expect(uiText({ components: [
      { component: 'Stat', label: 'change', value: '+2.5', unit: '%' },
      { component: 'KeyValue', items: [{ label: 'rate', value: '2.5%' }, { label: 'limit', value: '<0.1%' }] },
      { component: 'Table', columns: ['Name', 'Rate'], rows: [['worker', '42.1%'], ['api', '0%'], ['note', 'CPU 9%']] },
    ] })).toBe('change: +2.50%\n\n- rate: 2.50%\n- limit: <0.1%\n\nName\tRate\nworker\t42.10%\napi\t0.00%\nnote\tCPU 9%');
  });
  it('uses explicit percentage column units once, preserving other readings and comparisons', () => {
    expect(uiText({ components: [
      { component: 'Table', columns: ['主机', 'CPU %', '内存 (%)', '磁盘（％）', 'P99', '≥99%'],
        rows: [['hadoop101', 29.3, '63', '49.2%', 0.5, 2], ['hadoop102', 0, null, '<1%', 15, 0]] },
    ] })).toBe('主机\tCPU %\t内存 (%)\t磁盘（％）\tP99\t≥99%\nhadoop101\t29.30\t63.00\t49.20\t0.5\t2\nhadoop102\t0.00\t—\t<1%\t15\t0');
  });
  it('keeps texts, figures, key values and tables', () => {
    expect(uiText({ components: [
      { id: 'root', component: 'Text', text: '磁盘告警' },
      { id: 's', component: 'Stat', label: '使用率', value: 93, unit: '%' },
      { id: 'k', component: 'KeyValue', items: [{ label: '主机', value: 'db-1' }] },
      { id: 't', component: 'Table', columns: ['a', 'b'], rows: [[1, 'x']] },
      { id: 'c', component: 'Chart', kind: 'line', title: 'CPU', query: 'up' },
      { id: 'b', component: 'Button', child: 'root', action: { event: { name: 'go' } } },
    ] })).toBe('磁盘告警\n\n使用率: 93.00%\n\n- 主机: db-1\n\na\tb\n1\tx\n\nCPU');
    expect(uiText({ components: [
      { id: 'root', component: 'Summary', title: '连接池将满', text: '慢查询堆积' },
      { id: 's', component: 'Steps', items: [{ title: '定位' }, { title: '扩容' }] },
      { id: 'b', component: 'BarList', unit: '%', items: [{ label: 'web-1', value: 80 }] },
    ] })).toBe('连接池将满：慢查询堆积\n\n- 定位\n- 扩容\n\n- web-1: 80.00%');
  });
});

describe('actions', () => {
  it('round-trips what the person did', () => {
    const action = { name: 'inspect', label: '开始检查', context: { host: 'web-1', readOnly: true } };
    const content = actionMessage(action);
    expect(content.startsWith('```a2ui-action\n')).toBe(true);
    expect(parseAction(content)).toEqual(action);
    const source = {
      step_id: 7, component_id: 'inspect', panel_id: 'cpu',
      evidence: [{ component_id: 'plot', start: 10, end: 3610, source: 'Prometheus' }],
    };
    expect(parseAction(actionMessage({ ...action, source }))).toEqual({ ...action, source });
  });

  it('leaves typed messages alone', () => {
    expect(parseAction('```a2ui-action\nnot json\n```')).toBeNull();
    expect(parseAction('看看 web-1')).toBeNull();
    expect(parseAction('```a2ui-action\n{"label":"x"}\n```')).toBeNull();
  });
});
