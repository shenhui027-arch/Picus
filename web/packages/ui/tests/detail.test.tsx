import type { ComponentProps, ReactElement } from 'react';
import { renderToString } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { DetailHeader, Disclosure, PicusProvider, SeriesLegend, Timeline, TimelineItem } from '../src/index.js';

it('server-renders independent scopes with accessible disclosures and local control ids', () => {
  const html = renderToString(
    <PicusProvider theme="dark" density="compact">
      <DetailHeader title="A" metadata={0} />
      <Disclosure title="A" defaultOpen><Timeline><TimelineItem time="15:41">A</TimelineItem></Timeline></Disclosure>
      <PicusProvider theme="light">
        <DetailHeader title="B" headingLevel={2} />
        <Disclosure title="B" open={false}>B</Disclosure>
      </PicusProvider>
    </PicusProvider>,
  );
  expect(html).toContain('data-picus-theme="dark" data-picus-density="compact"');
  expect(html).toContain('data-picus-theme="light" data-picus-density="comfortable"');
  expect(html).toContain('<h2>B</h2>');
  const controls = Array.from(html.matchAll(/aria-expanded="(true|false)" aria-controls="([^"]+)"/g));
  expect(controls.map(match => match[1])).toEqual(['true', 'false']);
  expect(controls[0][2]).not.toBe(controls[1][2]);
  for (const [, , id] of controls) expect(html).toContain(`id="${id}"`);
  expect(html).toContain('<div hidden=""');
});

it('isolates a series and restores all when its pressed legend is activated again', () => {
  const onChange = vi.fn();
  const items = [{ value: 'a', label: 'A', color: 'currentColor' }, { value: 'b', label: 'B', color: 'currentColor' }];
  const legend = SeriesLegend({ label: 'Latency', items, value: 'a', onChange });
  const buttons = legend.props.children as ReactElement<ComponentProps<'button'>>[];
  expect(buttons.map(button => button.props['aria-pressed'])).toEqual([true, false]);
  buttons[1].props.onClick?.({} as never);
  buttons[0].props.onClick?.({} as never);
  expect(onChange.mock.calls).toEqual([['b'], [null]]);
});
