import type { ComponentProps, ReactElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { Segmented } from './Segmented';

it('keeps one tab stop and moves both focus and selection with the four arrow keys', () => {
  const options = ['flow', 'arch', 'deploy'].map(value => ({ value, label: value }));
  const onChange = vi.fn();
  const render = (value: string) => Segmented({ value, options, onChange, label: 'Topology view' });
  const group = render('flow');
  const markup = renderToStaticMarkup(group);
  expect(markup).toContain('role="radiogroup" aria-label="Topology view"');
  expect(markup.match(/tabindex="0"/g)).toHaveLength(1);
  expect(markup).toContain('aria-checked="true" tabindex="0"');

  const radios = group.props.children as ReactElement<ComponentProps<'button'>>[];
  const buttons = radios.map(radio => ({ focus: vi.fn(), click: () => radio.props.onClick?.({} as never) }));
  for (const [key, index, next] of [
    ['ArrowLeft', 0, 2], ['ArrowRight', 2, 0], ['ArrowDown', 0, 1], ['ArrowUp', 1, 0],
  ] as const) {
    const preventDefault = vi.fn();
    radios[index].props.onKeyDown?.({
      key, preventDefault, currentTarget: { parentElement: { querySelectorAll: () => buttons } },
    } as unknown as Parameters<NonNullable<ComponentProps<'button'>['onKeyDown']>>[0]);
    expect(preventDefault).toHaveBeenCalledOnce();
    expect(buttons[next].focus).toHaveBeenCalled();
    expect(onChange).toHaveBeenLastCalledWith(options[next].value);
  }
});

it('leaves modified arrow keys to the browser', () => {
  const options = ['flow', 'arch'].map(value => ({ value, label: value }));
  const onChange = vi.fn();
  const radios = Segmented({ value: 'flow', options, onChange, label: 'Topology view' }).props.children as ReactElement<ComponentProps<'button'>>[];
  for (const modifier of ['altKey', 'ctrlKey', 'metaKey']) {
    const preventDefault = vi.fn();
    radios[0].props.onKeyDown?.({
      key: 'ArrowRight', [modifier]: true, preventDefault, currentTarget: { parentElement: { querySelectorAll: () => [] } },
    } as unknown as Parameters<NonNullable<ComponentProps<'button'>['onKeyDown']>>[0]);
    expect(preventDefault).not.toHaveBeenCalled();
  }
  expect(onChange).not.toHaveBeenCalled();
});
