import { createInstance } from 'i18next';
import type { ComponentProps, MouseEvent } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { NavigationType, useBlocker } from 'react-router';
import { expect, it, vi } from 'vitest';
import terminalWorkspace from '../../../locales/en/terminalWorkspace.json';
import { Button, Dialog } from '../../../ui';
import { WorkspaceLeaveDialog } from './WorkspaceLeaveDialog';

vi.mock('react-router', async importOriginal => ({
  ...await importOriginal<typeof import('react-router')>(),
  useBlocker: vi.fn(),
}));

vi.mock('../../../ui', async importOriginal => {
  const actual = await importOriginal<typeof import('../../../ui')>();
  return {
    ...actual,
    Button: vi.fn(actual.Button),
    Dialog: vi.fn(({ open, children }: ComponentProps<typeof actual.Dialog>) => open ? <>{children}</> : null),
    // Render the dialog contents without the browser-only portal.
    DialogContent: ({ title, description, children }: ComponentProps<typeof actual.DialogContent>) => (
      <section><h2>{title}</h2><p>{description}</p>{children}</section>
    ),
  };
});

const location = (pathname: string, search = '') => ({ pathname, search, hash: '', state: null, key: pathname });

it('holds moves away from running shells until the workspace answers', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { terminalWorkspace } } });
  const onStay = vi.fn();
  const render = (activeSessions: number) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}><WorkspaceLeaveDialog activeSessions={activeSessions} onStay={onStay} /></I18nextProvider>,
  );
  const blocked = (pathname: string, search = '') => {
    const predicate = vi.mocked(useBlocker).mock.lastCall?.[0];
    if (typeof predicate !== 'function') throw new Error('Missing router blocker');
    return predicate({ currentLocation: location('/terminal/w/42'), nextLocation: location(pathname, search), historyAction: NavigationType.Push });
  };

  vi.mocked(useBlocker).mockReturnValue({ state: 'unblocked', location: undefined, reset: undefined, proceed: undefined });
  expect(render(0)).toBe('');
  expect(blocked('/terminal')).toBe(false);

  expect(render(2)).toBe('');
  expect(blocked('/terminal')).toBe(true);
  expect(blocked('/approvals')).toBe(true);
  expect(blocked('/terminal/w/42', '?tab=1')).toBe(false);

  const reset = vi.fn();
  const proceed = vi.fn();
  vi.mocked(useBlocker).mockReturnValue({ state: 'blocked', location: location('/terminal'), reset, proceed });
  const confirmation = render(2);
  expect(confirmation).toContain('Leaving will close 2 terminal sessions.');
  const stay = vi.mocked(Button).mock.calls.find(([props]) => props.children === terminalWorkspace.leave.stay)?.[0];
  expect(stay).toHaveProperty('data-autofocus', true);
  expect(proceed).not.toHaveBeenCalled();
  stay?.onClick?.({} as MouseEvent<HTMLButtonElement>);
  expect(reset).toHaveBeenCalledTimes(1);
  expect(onStay).toHaveBeenCalledTimes(1);
  expect(proceed).not.toHaveBeenCalled();

  vi.mocked(Dialog).mock.lastCall?.[0].onOpenChange?.(false);
  expect(reset).toHaveBeenCalledTimes(2);
  const leave = vi.mocked(Button).mock.calls.find(([props]) => props.children === terminalWorkspace.leave.confirm)?.[0];
  expect(leave).toHaveProperty('variant', 'danger');
  leave?.onClick?.({} as MouseEvent<HTMLButtonElement>);
  expect(proceed).toHaveBeenCalledTimes(1);
});
