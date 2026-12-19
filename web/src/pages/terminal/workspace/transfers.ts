import { downloadFile, saveBlob, TransferError, uploadFile, type Progress } from './api';

export type TransferState = 'queued' | 'running' | 'done' | 'failed' | 'cancelled';

export interface TransferItem {
  key: number;
  direction: 'upload' | 'download';
  name: string;
  /** The full remote path of the file. */
  path: string;
  size: number;
  loaded: number;
  /** Bytes per second, smoothed. */
  speed: number;
  state: TransferState;
  /** A failure: the short code ("exists", "too_large", "network") and the server's translated message when it sent one. */
  error?: { code: string; message?: string };
  sha256?: string;
  transferId?: number;
  overwrite: boolean;
  file?: File;
  /** When it was sent (ms since the epoch), for counting it against the window's cap. */
  startedAt?: number;
}

/** Transfers at once; the server allows two per window. */
const parallel = 2;

/**
 * The transfers of one window: a queue that runs two at a time. Lives outside React (like a pane) so
 * transfers carry on while the files panel is closed.
 */
export class TransferQueue {
  private items: TransferItem[] = [];
  private readonly listeners = new Set<() => void>();
  private readonly aborts = new Map<number, AbortController>();
  private next = 1;
  private disposed = false;

  constructor(private readonly windowId: number, private readonly hooks: { onFinished(item: TransferItem): void; onConflict(item: TransferItem): void }) {}

  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => { this.listeners.delete(listener); };
  };

  getItems = () => this.items;

  private change(key: number, change: Partial<TransferItem>) {
    if (this.disposed) return;
    this.items = this.items.map(item => (item.key === key ? { ...item, ...change } : item));
    this.listeners.forEach(listener => listener());
  }

  private add(item: Omit<TransferItem, 'key' | 'loaded' | 'speed'>) {
    if (this.disposed) return -1;
    const key = this.next++;
    this.items = [...this.items, { ...item, key, loaded: 0, speed: 0 }];
    this.listeners.forEach(listener => listener());
    this.pump();
    return key;
  }

  upload(file: File, path: string, overwrite: boolean) {
    return this.add({ direction: 'upload', name: file.name, path, size: file.size, state: 'queued', overwrite, file });
  }

  download(path: string, name: string, size: number) {
    return this.add({ direction: 'download', name, path, size, state: 'queued', overwrite: false });
  }

  /** Records a transfer refused before it started (a size or quota check here). */
  refuse(direction: 'upload' | 'download', name: string, path: string, size: number, code: string) {
    return this.add({ direction, name, path, size, state: 'failed', overwrite: false, error: { code } });
  }

  /** Bytes the window's count does not hold yet, for the quota check: queued and running transfers, and those done since it was read. */
  pendingBytes() {
    const { at } = this.limit;
    return this.items
      .filter(item => item.state === 'queued' || item.state === 'running' || (item.state === 'done' && item.startedAt !== undefined && item.startedAt > at))
      .reduce((sum, item) => sum + item.size, 0);
  }

  cancel(key: number) {
    const item = this.items.find(entry => entry.key === key);
    if (!item) return;
    if (item.state === 'queued') this.change(key, { state: 'cancelled' });
    else this.aborts.get(key)?.abort();
  }

  retry(key: number, overwrite?: boolean) {
    if (this.disposed) return;
    const item = this.items.find(entry => entry.key === key);
    if (!item || (item.state !== 'failed' && item.state !== 'cancelled')) return;
    if ((item.direction === 'upload' && !item.file) || item.error?.code === 'limit_reached') return;
    this.change(key, { state: 'queued', loaded: 0, speed: 0, error: undefined, overwrite: overwrite ?? item.overwrite });
    this.pump();
  }

  clearFinished() {
    this.items = this.items.filter(item => item.state === 'queued' || item.state === 'running');
    this.listeners.forEach(listener => listener());
  }

  /** The approver's cap on transfers: the window's numbers and when they were read. */
  private limit: { max: number | null; used: number; at: number } = { max: null, used: 0, at: 0 };

  setLimit(max: number | null, used: number, at: number) {
    const { limit } = this;
    if (limit.max === max && limit.used === used && limit.at === at) return;
    this.limit = { max, used, at };
    this.listeners.forEach(listener => listener());
  }

  /** Transfers still allowed: the window's count, less those this page started after it was read. Infinity without a cap. */
  left(): number {
    const { max, used, at } = this.limit;
    if (max === null) return Infinity;
    const since = this.items.filter(item => item.startedAt !== undefined && item.startedAt > at && (item.state === 'running' || item.state === 'done')).length;
    return Math.max(0, max - used - since);
  }

  private pump() {
    if (this.disposed) return;
    while (this.items.filter(item => item.state === 'running').length < parallel) {
      const item = this.items.find(entry => entry.state === 'queued');
      if (!item) return;
      // Over the cap: refused here, never sent.
      if (this.left() <= 0) {
        this.change(item.key, { state: 'failed', error: { code: 'limit_reached' } });
        continue;
      }
      void this.run(item);
    }
  }

  private async run(item: TransferItem) {
    const controller = new AbortController();
    this.aborts.set(item.key, controller);
    this.change(item.key, { state: 'running', loaded: 0, speed: 0, startedAt: Date.now() });
    let last = { at: performance.now(), loaded: 0 };
    let speed = 0;
    const onProgress = ({ loaded, total }: Progress) => {
      const now = performance.now();
      const elapsed = now - last.at;
      if (elapsed >= 250) {
        const instant = ((loaded - last.loaded) * 1000) / elapsed;
        speed = speed ? speed * 0.6 + instant * 0.4 : instant;
        last = { at: now, loaded };
      }
      this.change(item.key, { loaded, size: total || item.size, speed });
    };
    try {
      if (item.direction === 'upload') {
        const transfer = await uploadFile(this.windowId, item.path, item.file as File, item.overwrite, onProgress, controller.signal);
        if (this.disposed) return;
        this.change(item.key, { state: 'done', loaded: item.size, sha256: transfer?.sha256, transferId: transfer?.id, file: undefined });
      } else {
        const { blob, transferId } = await downloadFile(this.windowId, item.path, onProgress, controller.signal);
        if (this.disposed) return;
        saveBlob(blob, item.name);
        this.change(item.key, { state: 'done', loaded: blob.size, size: blob.size, transferId: transferId ?? undefined });
      }
    } catch (error) {
      if (this.disposed) return;
      const failure = error instanceof TransferError ? error : new TransferError('failed');
      if (failure.code === 'cancelled' && controller.signal.aborted) this.change(item.key, { state: 'cancelled' });
      else {
        this.change(item.key, { state: 'failed', error: { code: failure.code, message: failure.api?.message } });
        if (failure.code === 'exists') this.hooks.onConflict(this.items.find(entry => entry.key === item.key) as TransferItem);
      }
    } finally {
      this.aborts.delete(item.key);
      if (this.disposed) return;
      this.hooks.onFinished(this.items.find(entry => entry.key === item.key) as TransferItem);
      this.pump();
    }
  }

  dispose() {
    if (this.disposed) return;
    this.disposed = true;
    this.items = this.items.map(item => (item.state === 'queued' ? { ...item, state: 'cancelled' } : item));
    this.aborts.forEach(controller => controller.abort());
    this.aborts.clear();
    this.listeners.clear();
  }
}
