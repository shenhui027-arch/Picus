import { AlertTriangle, Search } from 'lucide-react';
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
  ToggleChips,
  toast,
} from '../../ui';
import { shortDigest } from './model';
import { unknownSettlement } from './runsModel';
import {
  useResolveRunStep,
  useStepOpStatus,
  type ResolutionOutcome,
  type StepRecord,
} from './runsApi';

const outcomes: ResolutionOutcome[] = ['succeeded', 'failed'];

export function UnknownResolveDialog({
  runId,
  step,
  open,
  onClose,
}: {
  runId: number;
  step: StepRecord | null;
  open: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation(['changeRuns', 'ui']);
  const askOp = useStepOpStatus(runId);
  const resolveStep = useResolveRunStep(runId);
  const [outcome, setOutcome] = useState<ResolutionOutcome | ''>('');
  const [note, setNote] = useState('');
  const [tried, setTried] = useState(false);

  const ledger = askOp.data;
  const settlement = ledger ? unknownSettlement(ledger.status) : null;
  const manual = settlement?.by === 'person';
  const checkedOutcome = manual ? outcome : settlement?.by === 'record' ? settlement.outcome : '';
  const settled = settlement?.by === 'refusal' && resolveStep.isSuccess;

  function handleClose() {
    if (resolveStep.isPending || askOp.isPending) return;
    askOp.reset();
    resolveStep.reset();
    setOutcome('');
    setNote('');
    setTried(false);
    onClose();
  }

  function handleAsk() {
    if (!step) return;
    resolveStep.reset();
    setOutcome('');
    setTried(false);
    askOp.mutate(step.id, {
      onSuccess: result => {
        // A refusal is the Edge's own answer: it settles the step the way a refused receipt would.
        if (unknownSettlement(result.status)?.by === 'refusal') resolveStep.mutate({ stepId: step.id, outcome: '', note: '' });
      },
    });
  }

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    setTried(true);
    if (!step || !checkedOutcome || !note.trim()) return;
    resolveStep.mutate(
      { stepId: step.id, outcome: checkedOutcome, note: note.trim() },
      {
        onSuccess: () => {
          toast({ title: t('changeRuns:unknown.submit'), tone: 'ok' });
          askOp.reset();
          resolveStep.reset();
          setOutcome('');
          setNote('');
          setTried(false);
          onClose();
        },
      },
    );
  }

  return (
    <Dialog open={open && Boolean(step)} onOpenChange={next => { if (!next) handleClose(); }}>
      <DialogContent size="lg" title={t('changeRuns:unknown.title')}>
        {step && (
          <form onSubmit={handleSubmit} noValidate className="flex flex-col gap-4">
            <div className="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-bg/50 px-3 py-2 text-xs">
              <code className="font-mono font-semibold text-fg">{step.device_name}</code>
              <span className="text-dim">#{step.seq}</span>
              {step.action && <code className="font-mono text-muted">{step.action}</code>}
              {step.op_id && (
                <code className="ml-auto font-mono text-dim">{shortDigest(step.op_id)}</code>
              )}
            </div>

            {/* Step 1: Query Edge ledger */}
            <div className="flex flex-col gap-2">
              <div className="flex items-center justify-between gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant={ledger ? 'secondary' : 'primary'}
                  disabled={askOp.isPending || resolveStep.isPending || settled}
                  onClick={handleAsk}
                >
                  {askOp.isPending || (settlement?.by === 'refusal' && resolveStep.isPending) ? <Spinner /> : <Search size={13} aria-hidden />}
                  {t('changeRuns:unknown.ask')}
                </Button>
                {!ledger && (
                  <span className="text-xs text-muted">{t('changeRuns:unknown.askFirst')}</span>
                )}
              </div>

              {askOp.isError && (
                <p role="alert" className="m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
                  {askOp.error.message}
                </p>
              )}

              {ledger && (
                <div className="flex flex-col gap-2 rounded-lg border border-line bg-panel-2/35 p-3 text-xs">
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge
                      tone={
                        ledger.status === 'succeeded'
                          ? 'ok'
                          : ledger.status === 'failed'
                            ? 'bad'
                            : ledger.status === 'in_progress' || ledger.status === 'unknown'
                              ? 'warn'
                              : 'neutral'
                      }
                    >
                      {t(`changeRuns:unknown.ledger.${ledger.status}`, { defaultValue: ledger.status })}
                    </Badge>
                    {ledger.op_id && <code className="font-mono text-dim">{shortDigest(ledger.op_id)}</code>}
                  </div>

                  {ledger.status === 'in_progress' && (
                    <p className="m-0 flex items-center gap-1.5 text-warn">
                      <AlertTriangle size={13} aria-hidden />
                      {t('changeRuns:unknown.inProgressWarn')}
                    </p>
                  )}

                  {(ledger.before?.installed_version || ledger.after?.installed_version) && (
                    <div className="font-mono text-muted">
                      {ledger.before?.installed_version || '—'} → {ledger.after?.installed_version || '—'}
                    </div>
                  )}

                  {ledger.status === 'refused' && ledger.reason && <p className="m-0 break-words text-muted">{ledger.reason}</p>}
                  {settled && <p role="status" className="ui-reveal m-0 text-ok">{t('changeRuns:unknown.refusalSettled')}</p>}

                  {ledger.result?.output && (
                    <pre className="m-0 max-h-36 overflow-auto rounded border border-line bg-code-bg px-2.5 py-2 font-mono text-[11px] leading-4 text-code-fg whitespace-pre-wrap break-words">
                      {ledger.result.output}
                    </pre>
                  )}
                </div>
              )}
            </div>

            {(manual || checkedOutcome) && <div className="flex flex-col gap-3">
              {manual ? <div className="flex flex-col gap-1.5">
                <span className="text-[13px] font-medium">{t('changeRuns:unknown.title')}</span>
                <ToggleChips<ResolutionOutcome>
                  single
                  value={outcome ? [outcome] : []}
                  options={outcomes.map(item => ({
                    value: item,
                    label: t(`changeRuns:unknown.outcome.${item}`),
                  }))}
                  onChange={([picked]) => {
                    resolveStep.reset();
                    setOutcome(picked ?? '');
                  }}
                />
              </div> : <span className="text-[13px] font-medium">{t(`changeRuns:unknown.outcome.${checkedOutcome}`)}</span>}

              <Field
                label={t('changeRuns:unknown.note')}
                error={tried && !note.trim() ? t('changeRuns:unknown.noteRequired') : undefined}
              >
                {control => (
                  <Textarea
                    {...control}
                    rows={3}
                    maxLength={500}
                    value={note}
                    onChange={event => {
                      resolveStep.reset();
                      setNote(event.target.value);
                    }}
                  />
                )}
              </Field>
            </div>}

            {resolveStep.isError && (
              <p role="alert" className="m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
                {resolveStep.error.message}
              </p>
            )}

            <DialogFooter>
              <Button disabled={resolveStep.isPending} onClick={handleClose}>
                {t(settled ? 'ui:dialog.close' : 'ui:dialog.cancel')}
              </Button>
              {(manual || checkedOutcome) && <Button
                type="submit"
                variant="primary"
                disabled={!checkedOutcome || !note.trim() || askOp.isPending || resolveStep.isPending}
              >
                {resolveStep.isPending && <Spinner />}
                {t('changeRuns:unknown.submit')}
              </Button>}
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
