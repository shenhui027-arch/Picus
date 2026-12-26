import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import type { MouseEvent } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import en from '../../locales/en/workflows.json';
import zhCN from '../../locales/zh-CN/workflows.json';
import { Button, toast, TooltipProvider } from '../../ui';
import type { Template, Workflow } from './api';
import { PresetBriefCards } from './templates';

const { navigate } = vi.hoisted(() => ({ navigate: vi.fn() }));
const fetchMock = vi.fn();
vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('react-router', async importOriginal => ({
  ...await importOriginal<typeof import('react-router')>(),
  useNavigate: () => navigate,
}));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return { ...ui, Button: vi.fn(ui.Button), toast: vi.fn() };
});

const preset: Template = {
  key: 'daily-health-brief', name: 'Daily health brief', description: 'Summarizes daily health.',
  can_enable: true,
  definition: { trigger: { type: 'schedule', position: { x: 0, y: 0 } }, steps: [], edges: [] },
};
const disabledPreset: Workflow = {
  id: 7, name: 'Renamed workflow', description: '', enabled: false, enabled_by: '', version: 1,
  trigger: preset.definition.trigger, step_count: 0, next_run_at: null, last_run: null,
  created_by: 'admin', updated_by: 'admin', created_at: '', updated_at: '', preset_key: preset.key,
};

async function renderCards(workflows: Workflow[], lang: 'en' | 'zh-CN' = 'en', overridePreset?: Template) {
  const i18n = createInstance();
  await i18n.init({ lng: lang, fallbackLng: false, resources: { en: { workflows: en }, 'zh-CN': { workflows: zhCN } } });
  const client = new QueryClient();
  const baseTemplate = overridePreset ?? preset;
  const template = lang === 'zh-CN' && !overridePreset ? { ...baseTemplate, name: '每日健康简报' } : baseTemplate;
  client.setQueryData(['me'], { role: 'admin', timezone: 'Asia/Shanghai' });
  client.setQueryData(['workflows', 'templates', lang], { items: [template], total: 1 });
  const onEnableExisting = vi.fn();
  vi.mocked(Button).mockClear();
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TooltipProvider>
          <MemoryRouter>
            <PresetBriefCards existingWorkflows={workflows} onEnableExisting={onEnableExisting} />
          </MemoryRouter>
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const action = vi.mocked(Button).mock.calls.find(([props]) => props.variant === 'secondary')?.[0];
  return {
    html, onEnableExisting,
    pressAction: () => {
      expect(action?.disabled).toBe(false);
      action?.onClick?.({} as MouseEvent<HTMLButtonElement>);
    },
  };
}

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal('fetch', fetchMock);
  navigate.mockReset();
  vi.mocked(toast).mockReset();
});

afterEach(() => vi.unstubAllGlobals());

it('offers confirmation for the same disabled preset after a rename or locale switch', async () => {
  for (const [lang, status, action] of [['zh-CN', '已停用', '重新启用'], ['en', 'Disabled', 'Re-enable']] as const) {
    const cards = await renderCards([disabledPreset], lang);
    expect(cards.html).toContain(`>${status}<`);
    expect(cards.html).toContain(`>${action}<`);
    cards.pressAction();
    expect(cards.onEnableExisting).toHaveBeenCalledExactlyOnceWith(disabledPreset.id);
  }
  expect(fetchMock).not.toHaveBeenCalled();
  expect(toast).not.toHaveBeenCalled();
});

it.each([
  { status: 201, enabled: true, confirm: false, success: true },
  { status: 200, enabled: true, confirm: false, success: false },
  { status: 200, enabled: false, confirm: true, success: false },
])('uses the returned workflow state for an enable response ($status, enabled=$enabled)', async ({ status, enabled, confirm, success }) => {
  const custom = { ...disabledPreset, id: 1, name: preset.name, preset_key: undefined };
  const cards = await renderCards([custom]);
  expect(cards.html).toContain('>Enable now<');
  fetchMock.mockResolvedValueOnce(Response.json({ ...disabledPreset, enabled }, { status }));

  cards.pressAction();
  await vi.waitFor(() => expect(confirm ? cards.onEnableExisting : navigate).toHaveBeenCalledOnce());

  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
    `/api/v1/workflows/templates/${preset.key}/enable?lang=en`,
    expect.objectContaining({ method: 'POST' }),
  );
  if (confirm) expect(cards.onEnableExisting).toHaveBeenCalledExactlyOnceWith(disabledPreset.id);
  else expect(cards.onEnableExisting).not.toHaveBeenCalled();
  if (enabled) expect(navigate).toHaveBeenCalledExactlyOnceWith(`/workflows/${disabledPreset.id}`);
  else expect(navigate).not.toHaveBeenCalled();
  if (success) expect(toast).toHaveBeenCalledExactlyOnceWith({ title: 'Created and enabled “Renamed workflow”', tone: 'ok' });
  else expect(toast).not.toHaveBeenCalled();
});

it('displays a Cron schedule badge on preset brief cards when trigger.cron is set', async () => {
  const cronPreset: Template = {
    ...preset,
    definition: {
      trigger: { type: 'schedule', cron: '30 8 * * *', timezone: 'Asia/Shanghai', position: { x: 0, y: 0 } },
      steps: [],
      edges: [],
    },
  };
  const zhCard = await renderCards([], 'zh-CN', cronPreset);
  expect(zhCard.html).toContain('Cron · 30 8 * * *');
  expect(zhCard.html).not.toContain('每天一次');

  const enCard = await renderCards([], 'en', cronPreset);
  expect(enCard.html).toContain('Cron · 30 8 * * *');
  expect(enCard.html).not.toContain('>Daily<');
});
