import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, expect, it, vi } from 'vitest';
import { useFramePacer } from './follow';
import type { Message, StreamEvent } from './types';

const text = (delta: string): StreamEvent => ({ type: 'text', delta, parent_step_id: null });
const done: StreamEvent = { type: 'done', message: { id: 42 } as Message };

function stream() {
  const page = Object.assign(new EventTarget(), { hidden: false });
  const frames = new Map<number, FrameRequestCallback>();
  let id = 0;
  vi.stubGlobal('document', page);
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
    frames.set(++id, cb);
    return id;
  });
  vi.stubGlobal('cancelAnimationFrame', (key: number) => frames.delete(key));
  const applied: StreamEvent[] = [];
  let pacer!: ReturnType<typeof useFramePacer>;
  function Reader() {
    pacer = useFramePacer(events => applied.push(...events));
    return null;
  }
  renderToStaticMarkup(createElement(Reader));
  return {
    pacer, applied, frames,
    visibility(hidden: boolean) {
      page.hidden = hidden;
      page.dispatchEvent(new Event('visibilitychange'));
    },
    paint() {
      for (const [key, cb] of [...frames]) {
        frames.delete(key);
        cb(16);
      }
    },
  };
}

afterEach(() => { vi.unstubAllGlobals(); });

it.each(['before', 'after'])('finishes in order when hidden %s flush without waiting for another paint', async timing => {
  const { pacer, visibility, paint, applied, frames } = stream();
  pacer.push(text('latency'));
  pacer.push(done);
  if (timing === 'before') visibility(true);
  const finished = pacer.flush();
  if (timing === 'after') visibility(true);
  expect(applied).toEqual([text('latency'), done]);
  expect(frames.size).toBe(0);
  await finished;
  visibility(false);
  paint();
  expect(applied).toEqual([text('latency'), done]);
});

it('discards a pending reply on reset and keeps the next visible reply paced', async () => {
  const { pacer, visibility, paint, applied } = stream();
  pacer.push(text('old'));
  pacer.push(done);
  const old = pacer.flush();
  pacer.reset();
  await old;
  pacer.push(text('new'));
  visibility(true);
  visibility(false);
  expect(applied).toEqual([]);
  pacer.push(done);
  const next = pacer.flush();
  paint();
  expect(applied).toEqual([text('n')]);
  visibility(true);
  expect(applied).toEqual([text('n'), text('ew'), done]);
  await next;
});
