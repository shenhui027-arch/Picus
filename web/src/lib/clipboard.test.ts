import { afterEach, expect, it, vi } from 'vitest';
import { copyToClipboard } from './clipboard';

function clipboardFallback(execCommand: (command: string) => boolean) {
  const area = { value: '', readOnly: false, style: {}, select: vi.fn(), remove: vi.fn() };
  const dialog = { append: vi.fn() };
  const focus = vi.fn();
  vi.stubGlobal('document', {
    createElement: vi.fn(() => area),
    activeElement: { closest: () => dialog, focus },
    execCommand,
  });
  return { area, dialog, focus };
}

afterEach(() => vi.unstubAllGlobals());

it('copies multiline text over HTTP and removes the temporary selection', async () => {
  vi.stubGlobal('window', { isSecureContext: false });
  vi.stubGlobal('navigator', {});
  const execCommand = vi.fn(() => true);
  const { area, dialog, focus } = clipboardFallback(execCommand);

  await expect(copyToClipboard('第一行\n第二行')).resolves.toBe(true);
  expect(area.value).toBe('第一行\n第二行');
  expect(dialog.append).toHaveBeenCalledWith(area);
  expect(area.select).toHaveBeenCalledOnce();
  expect(execCommand).toHaveBeenCalledExactlyOnceWith('copy');
  expect(area.remove).toHaveBeenCalledOnce();
  expect(focus).toHaveBeenCalledWith({ preventScroll: true });
});

it('tries the fallback after permission is denied and reports failure if both methods fail', async () => {
  vi.stubGlobal('window', { isSecureContext: true });
  const writeText = vi.fn().mockRejectedValue(new Error('Permission denied'));
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  const execCommand = vi.fn(() => { throw new Error('Unsupported command'); });
  const { area } = clipboardFallback(execCommand);

  await expect(copyToClipboard('text')).resolves.toBe(false);
  expect(writeText).toHaveBeenCalledExactlyOnceWith('text');
  expect(execCommand).toHaveBeenCalledExactlyOnceWith('copy');
  expect(area.remove).toHaveBeenCalledOnce();
});
