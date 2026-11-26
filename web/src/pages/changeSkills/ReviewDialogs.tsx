import { AlertTriangle, RefreshCw } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Button, Dialog, DialogContent, DialogFooter, Field, Spinner, Textarea, toast } from '../../ui';
import { useArchiveChangeSkill, usePublishChangeSkill, type ChangeSkillDraft } from './api';
import { normalizePlan } from './model';

export function PublishDialog({
  draft,
  loadedDigest,
  open,
  onOpenChange,
  onReload,
}: {
  draft: ChangeSkillDraft;
  loadedDigest: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onReload: () => void;
}) {
  const { t } = useTranslation('changeSkills');
  const publish = usePublishChangeSkill(draft.id);
  const plan = normalizePlan(draft.plan);
  const digestChanged = publish.error instanceof ApiError && publish.error.code === 'change_skill.digest_changed';

  function handleOpenChange(next: boolean) {
    if (!next && publish.isPending) return;
    if (!next) publish.reset();
    onOpenChange(next);
  }

  function handleConfirm() {
    publish.mutate(loadedDigest, {
      onSuccess: () => {
        toast({ title: t('review.published'), tone: 'ok' });
        onOpenChange(false);
      },
    });
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent size="md" title={t('review.publish')} description={t('review.publishConfirm')}>
        <div className="flex flex-col gap-2.5 text-[13px]">
          <div className="rounded-lg border border-line bg-bg/50 px-3 py-2">
            <p className="m-0 text-xs text-dim">{t('detail.digest')}</p>
            <code className="mt-0.5 block break-all font-mono text-xs text-code-fg">{loadedDigest}</code>
            <p className="m-0 mt-1.5 text-xs text-muted">
              {t('review.publishSummary', {
                steps: plan.steps.length,
                params: plan.params.length,
                rollbacks: plan.rollback.length,
              })}
            </p>
          </div>

          {!draft.executable && (
            <div role="note" className="flex items-start gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs leading-5 text-fg">
              <AlertTriangle size={14} aria-hidden className="mt-0.5 shrink-0 text-warn" />
              <span>{t('review.notExecutableHint')}</span>
            </div>
          )}

          {publish.isError && (
            <p role="alert" className="ui-reveal m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
              {publish.error.message}
            </p>
          )}
        </div>

        <DialogFooter>
          <Button disabled={publish.isPending} onClick={() => handleOpenChange(false)}>
            {t('review.cancel')}
          </Button>
          {digestChanged ? (
            <Button
              variant="primary"
              onClick={() => {
                publish.reset();
                onOpenChange(false);
                onReload();
              }}
            >
              <RefreshCw size={13} aria-hidden />
              {t('review.reloadToReview')}
            </Button>
          ) : (
            <Button variant="primary" disabled={publish.isPending} onClick={handleConfirm}>
              {publish.isPending && <Spinner />}
              {t('review.publish')}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ArchiveDialog({
  draftId,
  open,
  onOpenChange,
}: {
  draftId: number;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'review' });
  const archive = useArchiveChangeSkill(draftId);
  const [note, setNote] = useState('');

  function handleOpenChange(next: boolean) {
    if (!next && archive.isPending) return;
    if (!next) {
      archive.reset();
      setNote('');
    }
    onOpenChange(next);
  }

  function handleConfirm() {
    archive.mutate(note.trim(), {
      onSuccess: () => {
        toast({ title: t('archived') });
        setNote('');
        onOpenChange(false);
      },
    });
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent size="sm" title={t('archive')} description={t('archiveConfirm')}>
        <Field label={t('archiveNote')}>
          {control => (
            <Textarea
              {...control}
              data-autofocus
              rows={3}
              maxLength={2000}
              value={note}
              onChange={event => setNote(event.target.value)}
            />
          )}
        </Field>
        {archive.isError && (
          <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">
            {archive.error.message}
          </p>
        )}
        <DialogFooter>
          <Button disabled={archive.isPending} onClick={() => handleOpenChange(false)}>
            {t('cancel')}
          </Button>
          <Button variant="danger" disabled={archive.isPending} onClick={handleConfirm}>
            {archive.isPending && <Spinner />}
            {t('archive')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
