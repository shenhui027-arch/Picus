import type { ComponentProps, KeyboardEvent, MouseEvent, ReactElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import {
  Badge, DataState, FilterBar, Notice, Pagination, Skeleton, SkeletonRows, StatusDot, StatusLabel,
  Table, TableScroll, TBody, Td, Th, THead, TimeLabel, Tr,
} from '../src/data.js';

it('announces the loading list once regardless of the number of rows', () => {
  const html = renderToStaticMarkup(<SkeletonRows rows={5} label="正在加载服务" />);
  expect(html.match(/role="status"/g)).toHaveLength(1);
  expect(html).toContain('aria-label="正在加载服务"');
  expect(html.match(/<div aria-hidden="true"/g)).toHaveLength(5);
});

it('keeps a named filter group, local table density, visible status and machine-readable time', () => {
  const html = renderToStaticMarkup(<>
    <FilterBar label="來源" actions={<button>清除</button>}><input type="search" aria-label="服務" /></FilterBar>
    <Table density="compact">
      <TBody><Tr>
        <Td><StatusLabel tone="warn">待確認</StatusLabel></Td>
        <Td><TimeLabel dateTime="2026-11-20T23:35:00Z" secondary="UTC+8">07:35</TimeLabel></Td>
      </Tr></TBody>
    </Table>
  </>);
  expect(html).toMatch(/role="group" aria-label="來源".*<input.*<button>清除<\/button>/);
  expect(html).toMatch(/<table [^>]*data-picus-density="compact"/);
  expect(html).toMatch(/aria-hidden="true"[^>]*data-tone="warn".*<span>待確認<\/span>/);
  expect(html).toMatch(/<time dateTime="2026-11-20T23:35:00Z"[^>]*>07:35.*UTC\+8.*<\/time>/i);
});

it('keeps rows exposed during refresh and announces only the active sort column', () => {
  const html = renderToStaticMarkup(
    <TableScroll aria-label="Metrics">
      <Table busy aria-label="Sources">
        <THead><Tr><Th sort="none" onSort={vi.fn()}>Name</Th><Th sort="descending" onSort={vi.fn()}>Delay</Th></Tr></THead>
        <TBody><Tr selected onClick={vi.fn()}><Th scope="row">Trace</Th><Td align="right">42 ms</Td></Tr></TBody>
      </Table>
    </TableScroll>,
  );
  expect(html).toMatch(/<div [^>]*role="region"[^>]*tabindex="0"/);
  expect(html).toMatch(/<table [^>]*aria-busy="true"/);
  expect(html.match(/aria-sort=/g)).toHaveLength(1);
  expect(html).toMatch(/<th [^>]*aria-sort="descending"[^>]*><button type="button"/);
  expect(html).toMatch(/<tr [^>]*aria-selected="true"[^>]*tabindex="0"/);
  expect(html).toMatch(/<th scope="row"[^>]*>Trace<\/th><td [^>]*>42 ms/);
});

it('requests a new sort direction without mutating the active sort', () => {
  const onSort = vi.fn();
  for (const sort of ['none', 'ascending', 'descending'] as const) {
    const button = Th({ sort, onSort, children: 'Duration' }).props.children as ReactElement<ComponentProps<'button'>>;
    button.props.onClick?.({} as MouseEvent<HTMLButtonElement>);
  }
  expect(onSort.mock.calls).toEqual([['ascending'], ['descending'], ['ascending']]);
});

it('activates a focused row once and lets descendants and cancelled events keep their own keys', () => {
  const click = vi.fn();
  const row = { click };
  const onKeyDown = vi.fn((event: KeyboardEvent<HTMLTableRowElement>) => {
    if (event.shiftKey) event.preventDefault();
  });
  const props: ComponentProps<'tr'> = Tr({ onClick: vi.fn(), onKeyDown, tabIndex: -1 }).props;
  expect(props.tabIndex).toBe(-1);
  const press = (key: string, options = {}) => {
    const event = {
      key, currentTarget: row, target: row, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      ...options,
    };
    props.onKeyDown?.(event as unknown as KeyboardEvent<HTMLTableRowElement>);
    return event.defaultPrevented;
  };
  expect(press(' ')).toBe(true);
  expect(press('Enter')).toBe(true);
  expect(press('Enter', { repeat: true })).toBe(true);
  expect(press('Enter', { target: {} })).toBe(false);
  expect(press(' ', { altKey: true })).toBe(false);
  press('Enter', { shiftKey: true });
  expect(click).toHaveBeenCalledTimes(2);
  expect(onKeyDown).toHaveBeenCalledTimes(6);
});

it('ignores nested controls, portals and cancelled clicks while preserving ordinary cell clicks', () => {
  const onClick = vi.fn();
  const props: ComponentProps<'tr'> = Tr({ onClick }).props;
  const portal = { closest: () => null };
  const row = {};
  const click = (target: unknown, defaultPrevented = false) => {
    props.onClick?.({ currentTarget: row, target, defaultPrevented } as unknown as MouseEvent<HTMLTableRowElement>);
  };
  click({ closest: () => ({ tagName: 'BUTTON' }) });
  click(portal);
  click(row, true);
  expect(onClick).not.toHaveBeenCalled();
  click(row);
  click({ closest: () => row });
  expect(onClick).toHaveBeenCalledTimes(2);
});

it('lets clicks on passive [tabindex="0"][data-row-tooltip] triggers bubble to Tr while still blocking plain [tabindex]', () => {
  const onClick = vi.fn();
  const props: ComponentProps<'tr'> = Tr({ onClick }).props;
  const row = {};
  const matchesTabBoundary = (selector: string, hasTooltipAttr: boolean) =>
    selector.split(',').some(part => {
      const s = part.trim();
      if (s === '[tabindex]') return true;
      if (s === '[tabindex]:not([data-row-tooltip])') return !hasTooltipAttr;
      return false;
    });

  const tooltipTrigger = {
    closest: (selector: string) => (matchesTabBoundary(selector, true) ? tooltipTrigger : row),
  };
  const interactiveTabWidget = {
    closest: (selector: string) => (matchesTabBoundary(selector, false) ? interactiveTabWidget : row),
  };

  props.onClick?.({ currentTarget: row, target: interactiveTabWidget, defaultPrevented: false } as unknown as MouseEvent<HTMLTableRowElement>);
  expect(onClick).not.toHaveBeenCalled();

  props.onClick?.({ currentTarget: row, target: tooltipTrigger, defaultPrevented: false } as unknown as MouseEvent<HTMLTableRowElement>);
  expect(onClick).toHaveBeenCalledTimes(1);
});

it('distinguishes stale, missing and empty data from a successful reading and exposes recovery', () => {
  for (const state of ['loading', 'empty', 'missing', 'stale', 'error'] as const) {
    const html = renderToStaticMarkup(<DataState state={state} title={state} description="Metrics" action={<button>Retry</button>} />);
    expect(html).toContain(state === 'error' ? 'role="alert"' : 'role="status"');
    expect(html).toContain('>' + state + '</div>Metrics');
    expect(html).toContain('<button>Retry</button>');
    expect(html).not.toContain('data-tone="ok"');
  }
  expect(renderToStaticMarkup(<Notice tone="bad">Timeout</Notice>)).toContain('role="alert"');
  expect(renderToStaticMarkup(<Skeleton width="50%" />)).toContain('aria-hidden="true"');
});

it('gives standalone signals a name and hides repeated decoration from assistive technology', () => {
  const html = renderToStaticMarkup(<><StatusDot tone="warn" label="Stale" /><Badge tone="warn"><StatusDot />Stale</Badge></>);
  expect(html.match(/aria-label="Stale"/g)).toHaveLength(1);
  expect(html.match(/aria-hidden="true"/g)).toHaveLength(1);
});

it('clamps stale pages after filtering and disables both controls for no data or pending navigation', () => {
  const props = { 'aria-label': 'Hosts', previousLabel: 'Previous', nextLabel: 'Next', onPageChange: vi.fn(), page: 8, pageCount: 3 };
  const last = renderToStaticMarkup(<Pagination {...props} />);
  expect(last).toMatch(/<button [^>]*aria-label="Next"[^>]*disabled/);
  expect(last).toContain('<strong>3</strong> / 3');
  for (const state of [{ pageCount: 0 }, { page: 2, disabled: true }]) {
    expect(renderToStaticMarkup(<Pagination {...props} {...state} />).match(/disabled=""/g)).toHaveLength(2);
  }
  const controls = Pagination({ ...props, page: 2 }).props.children[1];
  const [prev, , next] = controls.props.children as ReactElement<ComponentProps<'button'>>[];
  prev.props.onClick?.({} as MouseEvent<HTMLButtonElement>);
  next.props.onClick?.({} as MouseEvent<HTMLButtonElement>);
  expect(props.onPageChange.mock.calls).toEqual([[1], [3]]);
});
