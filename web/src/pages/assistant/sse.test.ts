import { describe, expect, it } from 'vitest';
import { createSseParser } from './sse';

describe('createSseParser.flush', () => {
  it('dispatches a trailing event without a closing blank line and flushes split UTF-8 bytes at EOF', () => {
    const events: { event: string; data: string }[] = [];
    const parser = createSseParser(ev => events.push(ev));
    const enc = new TextEncoder();
    const textBytes = enc.encode('event: delta\ndata: {"text":"你好"}\n\nevent: done\ndata: {"msg":"完成"}');
    // Split inside the multi-byte UTF-8 character at the end of the stream.
    parser.push(textBytes.subarray(0, textBytes.length - 2));
    expect(events).toEqual([{ event: 'delta', data: '{"text":"你好"}' }]);
    parser.push(textBytes.subarray(textBytes.length - 2));
    expect(events).toHaveLength(1);
    parser.flush();
    expect(events).toEqual([
      { event: 'delta', data: '{"text":"你好"}' },
      { event: 'done', data: '{"msg":"完成"}' },
    ]);
  });

  it('handles trailing \\r at chunk boundary when flush closes the stream', () => {
    const events: { event: string; data: string }[] = [];
    const parser = createSseParser(ev => events.push(ev));
    const enc = new TextEncoder();
    parser.push(enc.encode('event: done\ndata: ok\r'));
    expect(events).toHaveLength(0);
    parser.flush();
    expect(events).toEqual([{ event: 'done', data: 'ok' }]);
  });
});
