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
    ] })).toBe('A: 0%\n\nB: —\n\n- C: —\n\nD\tE\n—\tfalse');
  });
  it('matches the visible ranking, scales ratios once and leaves existing percentages intact', () => {
    expect(uiText({ components: [
      { component: 'BarList', unit: 'ratio', limit: 2, items: [{ label: 'A', value: 0.01 }, { label: 'B', value: 0.29 }, { label: 'C', value: 0.75 }] },
      { component: 'Stat', label: 'D', value: '29%', unit: 'ratio' },
      { component: 'Stat', label: 'E', value: 0, unit: 'pct' },
    ] })).toBe('- C: 75%\n- B: 29%\n\nD: 29%\n\nE: 0%');
  });
  it('keeps texts, figures, key values and tables', () => {
    expect(uiText({ components: [
      { id: 'root', component: 'Text', text: '磁盘告警' },
      { id: 's', component: 'Stat', label: '使用率', value: 93, unit: '%' },
      { id: 'k', component: 'KeyValue', items: [{ label: '主机', value: 'db-1' }] },
      { id: 't', component: 'Table', columns: ['a', 'b'], rows: [[1, 'x']] },
      { id: 'c', component: 'Chart', kind: 'line', title: 'CPU', query: 'up' },
      { id: 'b', component: 'Button', child: 'root', action: { event: { name: 'go' } } },
    ] })).toBe('磁盘告警\n\n使用率: 93%\n\n- 主机: db-1\n\na\tb\n1\tx\n\nCPU');
    expect(uiText({ components: [
      { id: 'root', component: 'Summary', title: '连接池将满', text: '慢查询堆积' },
      { id: 's', component: 'Steps', items: [{ title: '定位' }, { title: '扩容' }] },
      { id: 'b', component: 'BarList', unit: '%', items: [{ label: 'web-1', value: 80 }] },
    ] })).toBe('连接池将满：慢查询堆积\n\n- 定位\n- 扩容\n\n- web-1: 80%');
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
