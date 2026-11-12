import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, DialogFooter } from '../../ui';
import { useDeleteDocument } from './api';

/** Asks before deleting a document, then deletes it. `onClose` runs on cancel and after a successful delete; `onDeleted` only after a delete. */
export function DeleteDialog({ doc, onClose, onDeleted }: { doc: { id: number; title: string }; onClose: () => void; onDeleted?: () => void }) {
  const { t } = useTranslation('knowledge');
  const deletion = useDeleteDocument();

  return (
    // Closing is refused while the request is in flight, so the outcome is never lost.
    <Dialog open onOpenChange={open => !open && !deletion.isPending && onClose()}>
      <DialogContent
        size="sm"
        title={t('delete.title', { title: doc.title })}
        description={t('delete.consequence')}
        onEscapeKeyDown={event => deletion.isPending && event.preventDefault()}
        onInteractOutside={event => deletion.isPending && event.preventDefault()}
      >
        {deletion.isError && <p role="alert" className="ui-reveal text-[13px] leading-5 text-bad-text">{deletion.error.message}</p>}
        <DialogFooter>
          <Button onClick={onClose} disabled={deletion.isPending}>{t('delete.cancel')}</Button>
          <Button variant="danger" disabled={deletion.isPending} onClick={() => deletion.mutate(doc.id, { onSuccess: () => { onDeleted?.(); onClose(); } })}>
            {deletion.isPending ? t('delete.deleting') : t('delete.confirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
