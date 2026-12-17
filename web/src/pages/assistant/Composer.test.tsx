import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import assistant from '../../locales/en/assistant.json';
import { TooltipProvider } from '../../ui';
import type { FollowupSelection } from './a2ui/followup';
import { Composer } from './Composer';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

async function renderComposer(selections?: FollowupSelection[]) {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant } } });
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <TooltipProvider>
            <Composer models={[]} defaultId={null} modelsLoading={false} modelsError={undefined} onRetryModels={vi.fn()}
              selections={selections} onRemoveSelection={vi.fn()} onClearSelections={vi.fn()}
              missing={false} isAdmin={false} busy={false} draft="" onDraft={vi.fn()} inputRef={{ current: null }}
              settings={{ modelId: null, reasoning: '', useKnowledge: true }} onSettings={vi.fn()}
              usage={undefined} replied={false} onSend={vi.fn()} onStop={vi.fn()} onOpenTools={vi.fn()} />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

it('names the knowledge base toggle even when its visible label is hidden', async () => {
  const html = await renderComposer();
  expect(html).toContain(`aria-label="${assistant.knowledge.label}" aria-pressed="true"`);
});

it('shows the removable source without injecting selected data into the draft', async () => {
  const html = await renderComposer([{
    ref: { kind: 'table', message_id: 12, step_id: 9, component_id: 'disk', rows: [0, 2] },
    label: 'Disk usage',
    detail: '2 rows',
  }, {
    ref: { kind: 'message', message_id: 17, quote: 'Disk full' },
    label: 'Reply',
    detail: 'Disk full',
  }]);
  expect(html).toContain('Clear all (2)');
  expect(html).toContain('Reply · Disk full');
  expect(html).toContain('Disk usage · 2 rows');
  expect(html).toContain(`aria-label="${assistant.followup.remove}"`);
  expect(html).toContain(`placeholder="${assistant.followup.placeholder}"`);
  expect(html).toMatch(/<textarea[^>]*><\/textarea>/);
});
