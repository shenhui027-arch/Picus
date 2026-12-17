import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import assistant from '../../locales/en/assistant.json';
import investigate from '../../locales/en/investigate.json';
import { TooltipProvider } from '../../ui';
import type { Step } from '../assistant/types';
import { ProcessTurns } from './ProcessTurns';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));
vi.mock('../../lib/session', () => ({ useTimezone: () => 'UTC' }));

it('exposes a short investigation and its failure filter without mounting tool results', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant, investigate } } });
  const call: Step = {
    id: 1, run_id: 1, seq: 1, parent_step_id: null, kind: 'tool', name: 'query_metrics',
    arguments: null, text: '', summary: '', result: 'private-detail', truncated: false,
    status: 'ok', error: '', ref: '', started_at: '2026-01-01T12:00:00Z', duration_ms: 32,
  };
  const loadStep = vi.fn();
  const loadThinking = vi.fn();
  const render = (steps: Step[]) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <TooltipProvider><ProcessTurns steps={steps} active={false} loadStep={loadStep} loadThinking={loadThinking} /></TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const mixed = render([call, { ...call, id: 2, seq: 2, status: 'error', error: 'timeout' }]);
  expect(mixed.match(/<time /g)).toHaveLength(2);
  expect(mixed).toContain('aria-pressed="false"');
  expect(mixed).not.toContain(call.result);
  expect(mixed.match(/aria-haspopup="dialog"/g)).toHaveLength(2);
  const historical = render([{ ...call, id: 9, kind: 'model', thought: true }, call]);
  expect(historical).toContain('aria-expanded="false"');
  expect(historical).not.toContain(call.result);
  expect(loadStep).not.toHaveBeenCalled();
  expect(loadThinking).not.toHaveBeenCalled();
  expect(render([call])).not.toContain('aria-pressed');
  expect(render(Array.from({ length: 20 }, (_, i) => ({ ...call, id: i + 1, seq: i + 1 })))).not.toContain('<time ');
});
