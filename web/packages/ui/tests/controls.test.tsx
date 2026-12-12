import type { ComponentProps, KeyboardEvent, ReactElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { Button, Field, IconButton, Input, Segmented, Switch, Textarea } from '../src/controls.js';

it('prevents a second submission while loading and preserves the accessible action name', () => {
  const action = renderToStaticMarkup(<Button loading type="submit" disabled={false}>Save</Button>);
  expect(action).toContain('type="submit"');
  expect(action).toContain('disabled=""');
  expect(action).toContain('aria-busy="true"');
  expect(action).toContain('Save');

  const icon = renderToStaticMarkup(<IconButton label="Refresh" tooltip={false} loading><svg /></IconButton>);
  expect(icon).toContain('aria-label="Refresh"');
  expect(icon).toContain('type="button"');
  expect(icon).not.toContain('title=');
});

it('labels each field independently and replaces the hint with an error linked to the control', () => {
  const form = renderToStaticMarkup(
    <form>
      <Field label="Name" hint="Public name">{control => <Input {...control} required />}</Field>
      <Field label="Notes" hint="Optional" error="Too long">{control => <Textarea {...control} />}</Field>
    </form>,
  );
  const ids = Array.from(form.matchAll(/<label for="([^"]+)"/g), match => match[1]);
  expect(new Set(ids).size).toBe(2);
  for (const id of ids) {
    expect(form).toContain(`id="${id}"`);
    expect(form).toContain(`aria-describedby="${id}-note"`);
    expect(form).toContain(`id="${id}-note"`);
  }
  expect(form).toContain('Public name');
  expect(form).not.toContain('Optional');
  expect(form).toMatch(/<textarea [^>]*aria-invalid="true"/);
  expect(form).toMatch(/role="alert"[^>]*>Too long/);
});

it('uses native checkbox form semantics while reporting the checked state', () => {
  const onCheckedChange = vi.fn();
  const onChange = vi.fn();
  const input = Switch({ name: 'notify', defaultChecked: true, onCheckedChange, onChange });
  const markup = renderToStaticMarkup(input);
  expect(markup).toContain('role="switch"');
  expect(markup).toContain('type="checkbox"');
  expect(markup).toContain('name="notify"');
  expect(markup).toContain('checked=""');
  input.props.onChange({ currentTarget: { checked: false } });
  expect(onCheckedChange).toHaveBeenCalledWith(false);
  expect(onChange).toHaveBeenCalledOnce();
});

it('keeps one tab stop and moves focus and selection together across enabled choices', () => {
  const options = [
    { label: 'Day', value: 'day' },
    { label: 'Week', value: 'week', disabled: true },
    { label: 'Month', value: 'month' },
  ] as const;
  const onChange = vi.fn();
  const group = Segmented({ label: 'Period', value: 'week', options, onChange });
  const markup = renderToStaticMarkup(group);
  expect(markup.match(/tabindex="0"/g)).toHaveLength(1);
  expect(markup).toMatch(/<button [^>]*tabindex="0"[^>]*>Day/);
  expect(markup).toMatch(/<button [^>]*aria-checked="true"[^>]*disabled=""[^>]*>Week/);

  const radios = group.props.children.props.children[1] as ReactElement<ComponentProps<'button'>>[];
  const available = radios.filter(radio => !radio.props.disabled);
  const enabled = available.map(radio => ({
    focus: vi.fn(),
    click: () => radio.props.onClick?.({} as never),
    matches: () => false,
    parentElement: { querySelectorAll: (): unknown => enabled },
  }));
  for (const [key, from, to] of [
    ['ArrowLeft', 0, 1], ['ArrowRight', 1, 0], ['ArrowDown', 0, 1], ['ArrowUp', 1, 0], ['End', 0, 1], ['Home', 1, 0],
  ] as const) {
    const preventDefault = vi.fn();
    available[from].props.onKeyDown?.({ key, preventDefault, currentTarget: enabled[from] } as unknown as KeyboardEvent<HTMLButtonElement>);
    expect(preventDefault).toHaveBeenCalledOnce();
    expect(enabled[to].focus).toHaveBeenCalled();
    expect(onChange).toHaveBeenLastCalledWith(to === 0 ? 'day' : 'month');
  }
  const preventDefault = vi.fn();
  radios[0].props.onKeyDown?.({ key: 'ArrowRight', altKey: true, preventDefault } as unknown as KeyboardEvent<HTMLButtonElement>);
  expect(preventDefault).not.toHaveBeenCalled();
});
