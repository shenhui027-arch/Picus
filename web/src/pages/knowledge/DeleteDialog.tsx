import { useEffect, useId, useRef } from 'react';
import { Button } from '../../ui';
import { useDeleteDocument } from './api';

/** Asks before deleting a document, then deletes it. `onClose` runs on cancel and after a successful delete; `onDeleted` only after a delete. */
export function DeleteDialog({ doc, onClose, onDeleted }: { doc: { id: number; title: string }; onClose: () => void; onDeleted?: () => void }) {
  const deletion = useDeleteDocument();
  const dialog = useRef<HTMLDivElement>(null);
  const titleId = useId();

  useEffect(() => {
    dialog.current?.focus();
  }, []);

  return (
    <div className="fixed inset-0 z-50 grid place-items-center bg-black/60 p-4" onKeyDown={event => event.key === 'Escape' && !deletion.isPending && onClose()}>
      <div ref={dialog} role="dialog" aria-modal="true" aria-labelledby={titleId} tabIndex={-1} className="flex w-full max-w-[440px] flex-col gap-3 rounded-[10px] border border-line bg-panel p-4 outline-none">
        <h2 id={titleId} className="text-sm font-semibold">删除「{doc.title}」？</h2>
        <p className="text-[13px] leading-5 text-muted">删除后检索不到这篇文档，原文件也一并删除，不能恢复。</p>
        {deletion.isError && <p role="alert" className="text-[13px] leading-5 text-bad">{deletion.error.message}</p>}
        <div className="flex justify-end gap-2">
          <Button onClick={onClose} disabled={deletion.isPending}>取消</Button>
          <Button variant="danger" disabled={deletion.isPending} onClick={() => deletion.mutate(doc.id, { onSuccess: () => { onDeleted?.(); onClose(); } })}>
            {deletion.isPending ? '正在删除' : '确认删除'}
          </Button>
        </div>
      </div>
    </div>
  );
}
