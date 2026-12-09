import { describe, expect, it } from 'vitest';
import { actionMessage, blockText, catalogId, componentNames, parseAction, parseBlock, plainReply } from './format';

const short = JSON.stringify([
  { updateComponents: { surfaceId: 's1', components: [{ id: 'root', component: 'Stat', label: '错误率', value: 2.3, unit: '%' }] } },
  { updateDataModel: { surfaceId: 's1', value: { a: 1 } } },
]);

describe('parseBlock', () => {
  it('completes messages the way the server does', () => {
    const messages = parseBlock(short)!;
    expect(messages.map(m => Object.keys(m).find(k => k !== 'version'))).toEqual(['createSurface', 'updateComponents', 'updateDataModel']);
    expect(messages.every(m => m.version === '1.0')).toBe(true);
    expect(messages[0].createSurface).toEqual({ surfaceId: 's1', catalogId });
  });

  it('keeps a completed block as it is', () => {
    const completed = parseBlock(short)!;
    expect(parseBlock(JSON.stringify(completed))).toEqual(completed);
  });

  it('gives null while the block is incomplete', () => {
    expect(parseBlock('')).toBeNull();
    expect(parseBlock('[{"updateComponents":')).toBeNull();
    expect(parseBlock('[1]')).toBeNull();
  });

  it('lists the components used', () => {
    expect(componentNames(parseBlock(short)!)).toEqual(['Stat']);
  });
});

describe('readable text', () => {
  it('keeps texts, figures, key values and tables', () => {
    const body = JSON.stringify([{ updateComponents: { components: [
      { id: 'root', component: 'Text', text: '磁盘告警' },
      { id: 's', component: 'Stat', label: '使用率', value: 93, unit: '%' },
      { id: 'k', component: 'KeyValue', items: [{ label: '主机', value: 'db-1' }] },
      { id: 't', component: 'Table', columns: ['a', 'b'], rows: [[1, 'x']] },
      { id: 'b', component: 'Button', child: 'root', action: { event: { name: 'go' } } },
    ] } }]);
    expect(blockText(body)).toBe('磁盘告警\n\n使用率: 93%\n\n- 主机: db-1\n\na\tb\n1\tx');
  });

  it('replaces blocks in a reply for copying', () => {
    expect(plainReply(`结论\n\n\`\`\`a2ui\n${short}\n\`\`\`\n\n后文`)).toBe('结论\n\n错误率: 2.3%\n\n后文');
    expect(plainReply('普通回答')).toBe('普通回答');
  });
});

describe('actions', () => {
  it('round-trips what the person did', () => {
    const action = { name: 'inspect', label: '开始检查', context: { host: 'web-1', readOnly: true } };
    const content = actionMessage(action);
    expect(content.startsWith('```a2ui-action\n')).toBe(true);
    expect(parseAction(content)).toEqual(action);
  });

  it('leaves typed messages alone', () => {
    expect(parseAction('```a2ui-action\nnot json\n```')).toBeNull();
    expect(parseAction('看看 web-1')).toBeNull();
    expect(parseAction('```a2ui-action\n{"label":"x"}\n```')).toBeNull();
  });
});
