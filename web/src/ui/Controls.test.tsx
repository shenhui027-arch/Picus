import { createInstance } from 'i18next';
import { Bell } from 'lucide-react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import common from '../locales/en/common.json';
import {
  FilterSelect,
  IconButton,
  Labels,
  SearchBox,
  Select,
  SelectTrigger,
  SelectValue,
  StatusPill,
  TooltipProvider,
} from './index';

vi.mock('../i18n', () => ({ default: { language: 'en' } }));

it('renders FilterSelect with unified focus framing, size scaling, and disabled state', () => {
  const html = renderToStaticMarkup(
    <FilterSelect
      label="State"
      value=""
      onChange={vi.fn()}
      options={[{ value: '', label: 'All' }, { value: 'open', label: 'Open' }]}
      size="xs"
      disabled
    />,
  );
  expect(html).toContain('aria-disabled="true"');
  expect(html).toContain('has-[:focus-visible]:outline-2');
  expect(html).toContain('h-[calc(var(--control-height)-8px)]');
  expect(html).toContain('data-quiet-focus=""');
  expect(html).toContain('disabled=""');
});

it('renders IconButton loading state with Spinner and aria-busy', () => {
  const html = renderToStaticMarkup(
    <TooltipProvider>
      <IconButton label="Refresh" size="lg" loading>
        <Bell size={16} />
      </IconButton>
    </TooltipProvider>,
  );
  expect(html).toContain('aria-busy="true"');
  expect(html).toContain('disabled=""');
  expect(html).toContain('size-[calc(var(--control-height)+4px)]');
  expect(html).toContain('animate-spin');
});

it('forwards StatusPill attributes and supports size props on Select and SearchBox', () => {
  const html = renderToStaticMarkup(
    <>
      <StatusPill tone="ok" className="custom-pill" data-testid="pill">Ready</StatusPill>
      <SearchBox label="Search" value="" onChange={vi.fn()} placeholder="Search" size="sm" disabled />
      <Select value="a" onValueChange={vi.fn()}>
        <SelectTrigger size="lg" aria-label="Pick">
          <SelectValue />
        </SelectTrigger>
      </Select>
    </>,
  );
  expect(html).toContain('custom-pill');
  expect(html).toContain('data-testid="pill"');
  expect(html).toContain('picus-control--sm');
  expect(html).toContain('h-[calc(var(--control-height)+4px)]');
});

it('renders semantic MissingValue in Labels instead of a raw dash', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { common } } });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <Labels labels={{}} />
    </I18nextProvider>,
  );
  expect(html).toContain('class="picus-missing"');
  expect(html).toContain('class="picus-visually-hidden"');
});
