import { AlertTriangle, RotateCcw } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  Field,
  Spinner,
  Textarea,
  toast,
} from '../../ui';
import { useRollbackChangeRun, type ChangeRun } from './runsApi';
import { partitionRollback } from './runsModel';

export function RollbackDialog({
  run,
  open,
  onClose,
}: {
  run: ChangeRun;
  open: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation(['changeRuns', 'ui']);
  const rollback = useRollbackChangeRun(run.id);
  const [note, setNote] = useState('');
  const { previewTargets } = partitionRollback(run);

  function handleClose() {
    if (rollback.isPending) return;
    rollback.reset();
    setNote('');
    onClose();
  }

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    rollback.mutate(note.trim(), {
      onSuccess: () => {
        toast({ title: t('changeRuns:rollback.title'), tone: 'info' });
        setNote('');
        onClose();
      },
    });
  }

  return (
    <Dialog open={open} onOpenChange={next => { if (!next) handleClose(); }}>
      <DialogContent size="lg" title={t('changeRuns:rollback.title')}>
        <form onSubmit={handleSubmit} className="flex flex-col gap-3.5">
          <div role="note" className="flex flex-col gap-1 rounded-lg border border-warn/40 bg-warn-soft px-3.5 py-2.5 text-xs leading-5 text-fg">
            <span className="flex items-center gap-1.5 font-semibold text-warn">
              <AlertTriangle size={13} aria-hidden />
              {t('changeRuns:rollback.onlyPoint')}
            </span>
            <span className="text-muted">{t('changeRuns:rollback.perStepNote')}</span>
          </div>

          {previewTargets.length === 0 ? (
            <p className="m-0 rounded-lg border border-dashed border-line px-3.5 py-4 text-center text-xs text-dim">
              {t('changeRuns:rollback.empty')}
            </p>
          ) : (
            <ul className="ui-scroll m-0 flex max-h-60 list-none flex-col divide-y divide-panel-2 overflow-y-auto rounded-lg border border-line p-0">
              {previewTargets.map(item => (
                <li key={item.seq} className="flex flex-col gap-1 px-3 py-2.5 text-xs">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="tabular-nums text-dim">#{item.seq}</span>
                    <code className="font-mono text-fg">{item.device}</code>
                    <Badge tone="neutral">{item.role}</Badge>
                    <span className="font-medium text-fg">{item.title}</span>
                    {item.manual ? (
                      <Badge tone="warn">{t('changeRuns:rollback.manual')}</Badge>
                    ) : (
                      item.action && <code className="ml-auto font-mono text-code-fg">{item.action}</code>
                    )}
                  </div>
                  {item.manual && (
                    <p className="m-0 text-warn">{item.manual}</p>
                  )}
                </li>
              ))}
            </ul>
          )}

          <Field label={t('changeRuns:rollback.note')}>
            {control => (
              <Textarea
                {...control}
                rows={2}
                maxLength={500}
                value={note}
                onChange={event => setNote(event.target.value)}
              />
            )}
          </Field>

          {rollback.isError && (
            <p role="alert" className="m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
              {rollback.error.message}
            </p>
          )}

          <DialogFooter>
            <Button disabled={rollback.isPending} onClick={handleClose}>
              {t('ui:dialog.cancel')}
            </Button>
            <Button type="submit" variant="danger" disabled={rollback.isPending}>
              {rollback.isPending ? <Spinner /> : <RotateCcw size={13} aria-hidden />}
              {t('changeRuns:rollback.confirm')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
