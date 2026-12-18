import type { ComponentProps, ReactElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { Segmented, segmentedRadios } from './Segmented';

it('keeps one tab stop and moves both focus and selection with the four arrow keys', () => {
  const options = ['flow', 'arch', 'deploy'].map(value => ({ value, label: value }));
  const onChange = vi.fn();
  const markup = renderToStaticMarkup(<Segmented value="flow" options={options} onChange={onChange} label="Topology view" />);
  expect(markup).toContain('role="radiogroup" aria-label="Topology view"');
  expect(markup.match(/tabindex="0"/g)).toHaveLength(1);
  expect(markup).toContain('aria-checked="true" tabindex="0"');

  const radios = segmentedRadios({ value: 'flow', options, onChange, thumbShown: false }) as ReactElement<ComponentProps<'button'>>[];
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
  const radios = segmentedRadios({ value: 'flow', options, onChange, thumbShown: false }) as ReactElement<ComponentProps<'button'>>[];
  for (const modifier of ['altKey', 'ctrlKey', 'metaKey']) {
    const preventDefault = vi.fn();
    radios[0].props.onKeyDown?.({
      key: 'ArrowRight', [modifier]: true, preventDefault, currentTarget: { parentElement: { querySelectorAll: () => [] } },
    } as unknown as Parameters<NonNullable<ComponentProps<'button'>['onKeyDown']>>[0]);
    expect(preventDefault).not.toHaveBeenCalled();
  }
  expect(onChange).not.toHaveBeenCalled();
});

it('supports Home/End navigation and skips disabled options', () => {
  const options = [
    { value: 'a', label: 'A', disabled: true },
    { value: 'b', label: 'B' },
    { value: 'c', label: 'C', disabled: true },
    { value: 'd', label: 'D' },
  ];
  const onChange = vi.fn();
  const radios = segmentedRadios({ value: 'b', options, onChange, thumbShown: false, size: 'sm' }) as ReactElement<ComponentProps<'button'>>[];
  const buttons = radios.map(radio => ({ focus: vi.fn(), click: () => radio.props.onClick?.({} as never) }));
  const trigger = (index: number, key: string) => {
    const preventDefault = vi.fn();
    radios[index].props.onKeyDown?.({
      key,
      preventDefault,
      currentTarget: { parentElement: { querySelectorAll: () => buttons } },
    } as unknown as Parameters<NonNullable<ComponentProps<'button'>['onKeyDown']>>[0]);
    return preventDefault;
  };

  expect(trigger(1, 'ArrowRight')).toHaveBeenCalledOnce();
  expect(buttons[3].focus).toHaveBeenCalled();
  expect(onChange).toHaveBeenLastCalledWith('d');

  expect(trigger(3, 'Home')).toHaveBeenCalledOnce();
  expect(buttons[1].focus).toHaveBeenCalled();
  expect(onChange).toHaveBeenLastCalledWith('b');

  expect(trigger(1, 'End')).toHaveBeenCalledOnce();
  expect(buttons[3].focus).toHaveBeenCalledTimes(2);
  expect(onChange).toHaveBeenLastCalledWith('d');

  const disabledGroup = renderToStaticMarkup(
    <Segmented value="b" options={options} onChange={onChange} label="Disabled view" disabled size="xs" />,
  );
  expect(disabledGroup).toContain('aria-disabled="true"');
  expect(disabledGroup).toContain('h-[calc(var(--control-height)-8px)]');
});
