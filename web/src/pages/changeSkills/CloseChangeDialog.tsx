import { Flag } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, DialogFooter, Field, Spinner, Textarea, ToggleChips } from '../../ui';
import { useCloseChange, type ChangeOutcome } from './api';

const outcomes: ChangeOutcome[] = ['success', 'partial', 'failed'];

/** "Close the change": labels an open change with its outcome so it can be turned into a skill. */
export function CloseChangeTrigger({ changeId }: { changeId: number }) {
  const { t } = useTranslation('changeSkills');
  const close = useCloseChange(changeId);
  const [open, setOpen] = useState(false);
  const [outcome, setOutcome] = useState<ChangeOutcome>('success');
  const [note, setNote] = useState('');

  function handleOpenChange(next: boolean) {
    if (!next && close.isPending) return;
    if (next) {
      close.reset();
      setOutcome('success');
      setNote('');
    }
    setOpen(next);
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    close.mutate({ outcome, note: note.trim() }, { onSuccess: () => setOpen(false) });
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <Button onClick={() => handleOpenChange(true)}>
        <Flag size={14} aria-hidden />
        {t('close.action')}
      </Button>
      <DialogContent size="sm" title={t('close.title')}>
        <form onSubmit={submit} noValidate className="flex flex-col gap-3.5">
          <p className="m-0 text-[13px] leading-5 text-muted">{t('close.note')}</p>
          <div className="flex flex-col gap-1">
            <span id="change-outcome" className="text-[13px] font-medium">{t('close.outcome')}</span>
            <ToggleChips
              single aria-labelledby="change-outcome" value={[outcome]}
              options={outcomes.map(value => ({ value, label: t(`detail.outcome.${value}`) }))}
              onChange={([next]) => setOutcome((next as ChangeOutcome) ?? 'success')}
            />
          </div>
          <Field label={t('close.remark')}>
            {control => <Textarea {...control} rows={3} maxLength={1000} value={note} onChange={event => setNote(event.target.value)} />}
          </Field>
          {close.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{close.error.message}</p>}
          <DialogFooter>
            <Button onClick={() => handleOpenChange(false)}>{t('close.cancel')}</Button>
            <Button type="submit" variant="primary" disabled={close.isPending}>{close.isPending && <Spinner />}{t('close.submit')}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
