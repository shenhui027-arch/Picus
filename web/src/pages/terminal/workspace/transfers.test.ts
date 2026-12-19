import { describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
  uploadFile: vi.fn(),
  downloadFile: vi.fn(),
  saveBlob: vi.fn(),
}));

vi.mock('./api', () => ({
  uploadFile: mocks.uploadFile,
  downloadFile: mocks.downloadFile,
  saveBlob: mocks.saveBlob,
  TransferError: class TransferError extends Error {
    constructor(readonly code: string, readonly api?: { message?: string }) {
      super(code);
    }
  },
}));

import { TransferQueue } from './transfers';

describe('TransferQueue disposal', () => {
  it('cancels queued work and prevents post-dispose hooks or further pump scheduling', async () => {
    let rejectInFlight!: (reason?: unknown) => void;
    mocks.downloadFile.mockImplementationOnce(
      () => new Promise((_resolve, reject) => {
        rejectInFlight = reject;
      }),
    );

    const onFinished = vi.fn();
    const onConflict = vi.fn();
    const queue = new TransferQueue(1, { onFinished, onConflict });

    queue.download('/a.log', 'a.log', 100);
    queue.download('/b.log', 'b.log', 200);
    queue.download('/c.log', 'c.log', 300);

    expect(mocks.downloadFile).toHaveBeenCalledTimes(2);
    expect(queue.getItems().find(i => i.name === 'c.log')?.state).toBe('queued');

    queue.dispose();
    expect(queue.getItems().find(i => i.name === 'c.log')?.state).toBe('cancelled');

    rejectInFlight(new Error('aborted'));
    await Promise.resolve();
    await Promise.resolve();

    expect(onFinished).not.toHaveBeenCalled();
    expect(onConflict).not.toHaveBeenCalled();
    expect(mocks.downloadFile).toHaveBeenCalledTimes(2);
    expect(queue.download('/d.log', 'd.log', 400)).toBe(-1);
    queue.retry(1);
    expect(mocks.downloadFile).toHaveBeenCalledTimes(2);
  });
});
