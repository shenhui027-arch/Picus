import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { Children, isValidElement, type ComponentProps, type MouseEvent } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import terminalWorkspace from '../../../locales/en/terminalWorkspace.json';
import { Button, DropdownMenuContent, DropdownMenuItem, TooltipProvider } from '../../../ui';
import { maxShells, type WindowDetail } from './api';
import { keyLabel } from './shortcuts';
import { TopBar } from './TopBar';

vi.mock('../../../i18n', () => ({ default: { language: 'en' } }));
vi.mock('../../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../../ui')>();
  return {
    ...ui,
    Button: vi.fn(ui.Button),
    // Keep the menu actions available to the test without a browser portal.
    DropdownMenuContent: vi.fn((_props: ComponentProps<typeof ui.DropdownMenuContent>) => null),
  };
});

it('keeps the target and end button in the compact toolbar and moves split and appearance actions to More', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { terminalWorkspace, terminal: {} } } });
  const win = {
    device_id: 42, device_name: 'checkout-worker-with-a-long-name', login_user: 'operator',
    shell: '/bin/bash', can_end: true, recorded: false, expires_at: '2100-01-01T00:00:00Z',
  } as WindowDetail;
  const onSplit = vi.fn();
  const onSettingsOpen = vi.fn();
  const onEnd = vi.fn();
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <TooltipProvider>
            <TopBar window={win} over={false} shells={1} canOpen filesOpen={false} settingsOpen={false}
              settings={null} shortcuts={null} onSettingsOpen={onSettingsOpen} onNewTab={vi.fn()}
              onSplit={onSplit} onSearch={vi.fn()} onPalette={vi.fn()} broadcast={false} onBroadcast={vi.fn()} onFiles={vi.fn()} onEnd={onEnd} onPopoverClosed={vi.fn()} />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  expect(html).toContain('>checkout-worker-with-a-long-name</span>');
  expect(html).toContain('>operator</span>');
  expect(html).toContain('aria-label="More actions"');
  expect(html).toContain('End window</button>');
  expect(html.match(/^<div class="([^"]+)"/)?.[1].split(' ')).not.toContain('overflow-x-auto');
  const end = vi.mocked(Button).mock.lastCall?.[0];
  expect(end?.variant).toBe('danger');
  end?.onClick?.({} as MouseEvent<HTMLButtonElement>);
  expect(onEnd).toHaveBeenCalledOnce();

  const menu = vi.mocked(DropdownMenuContent).mock.lastCall?.[0];
  const select = (label: string) => {
    const item = Children.toArray(menu?.children).find(
      child => isValidElement<ComponentProps<typeof DropdownMenuItem>>(child) &&
        Children.toArray(child.props.children).includes(label),
    );
    if (!isValidElement<ComponentProps<typeof DropdownMenuItem>>(item)) throw new Error(`Missing menu item: ${label}`);
    const event = new Event('select', { cancelable: true });
    item.props.onSelect?.(event);
    menu?.onCloseAutoFocus?.(event);
  };
  select(terminalWorkspace.cmd.splitRight);
  expect(onSplit).toHaveBeenCalledWith('row');
  select(terminalWorkspace.cmd.appearance);
  expect(onSettingsOpen).toHaveBeenCalledWith(true);
});

it('gives disabled More items their reason and enabled ones their shortcut', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { terminalWorkspace, terminal: {} } } });
  const win = {
    device_id: 42, device_name: 'checkout-worker', login_user: 'operator', upload: true,
    shell: '/bin/bash', can_end: false, recorded: false, expires_at: '2100-01-01T00:00:00Z',
  } as WindowDetail;
  renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <TooltipProvider>
            <TopBar window={win} over={false} shells={maxShells} canOpen={false} filesOpen={false} settingsOpen={false}
              settings={null} shortcuts={null} onSettingsOpen={vi.fn()} onNewTab={vi.fn()}
              onSplit={vi.fn()} onSearch={vi.fn()} onPalette={vi.fn()} broadcast={false} onBroadcast={vi.fn()} onFiles={vi.fn()} onEnd={vi.fn()} onPopoverClosed={vi.fn()} />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  const menu = vi.mocked(DropdownMenuContent).mock.lastCall?.[0];
  const item = (label: string) => {
    const found = Children.toArray(menu?.children).find(
      child => isValidElement<ComponentProps<typeof DropdownMenuItem>>(child) &&
        Children.toArray(child.props.children).includes(label),
    );
    if (!isValidElement<ComponentProps<typeof DropdownMenuItem>>(found)) throw new Error(`Missing menu item: ${label}`);
    return { props: found.props, html: renderToStaticMarkup(<>{found.props.children}</>) };
  };
  const full = terminalWorkspace.bar.full.replace('{{max}}', String(maxShells));
  for (const label of [terminalWorkspace.cmd.newTab, terminalWorkspace.cmd.splitRight, terminalWorkspace.cmd.splitDown]) {
    const entry = item(label);
    expect(entry.props.disabled).toBe(true);
    expect(entry.html).toContain(full);
    expect(entry.html).not.toContain('<kbd');
  }
  const search = item(terminalWorkspace.cmd.search);
  expect(search.props['aria-keyshortcuts']).toBe('Alt+Shift+F');
  expect(search.html).toContain(`<kbd`);
  expect(search.html).toContain(`>${keyLabel('F')}</kbd>`);
  expect(item(terminalWorkspace.cmd.files).html).toContain(`>${keyLabel('E')}</kbd>`);
});
