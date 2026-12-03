import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../../ui';
import { conditionTone, FilterChip } from './parts';

it.each([
  ['Ready', 'True', 'ok'],
  ['Ready', 'False', 'bad'],
  ['Ready', 'Unknown', 'warn'],
  ['DiskPressure', 'True', 'warn'],
  ['MemoryPressure', 'True', 'warn'],
  ['PIDPressure', 'True', 'warn'],
  ['NetworkUnavailable', 'True', 'bad'],
  ['DiskPressure', 'False', 'ok'],
  ['MemoryPressure', 'False', 'ok'],
  ['PIDPressure', 'False', 'ok'],
  ['NetworkUnavailable', 'False', 'ok'],
  ['CustomCondition', 'True', 'neutral'],
])('renders %s=%s with tone %s', (type, status, tone) => {
  expect(conditionTone({ type, status })).toBe(tone);
});

it('keeps the filter chip clear button in the chip accent color over IconButton defaults', () => {
  const html = renderToStaticMarkup(createElement(TooltipProvider, null,
    createElement(FilterChip, { label: 'node-1', onClear: vi.fn(), clearLabel: 'Clear node' })));
  expect(html).toMatch(/aria-label="Clear node"[^>]*class="[^"]*!size-6 !text-accent-text/);
});
