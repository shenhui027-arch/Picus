import { Upload } from 'lucide-react';
import { useEffect, useRef, useState, type DragEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Dialog, DialogContent, DialogFooter, Spinner } from '../../ui';
import { useUploadSkill } from './api';
import { FindingList } from './parts';

/** Uploads a single `.zip` skill package, showing validation findings or asking before overwriting an existing skill. */
export function UploadDialog({ open, onDone }: { open: boolean; onDone: () => void }) {
  const { t } = useTranslation('skills', { keyPrefix: 'upload' });
  const { t: tc } = useTranslation('skills');
  const upload = useUploadSkill();
  const picker = useRef<HTMLInputElement>(null);
  const doneRef = useRef<HTMLButtonElement>(null);
  const [file, setFile] = useState<File | null>(null);
  const [dragging, setDragging] = useState(false);

  const busy = upload.isPending;
  const done = upload.isSuccess && !!upload.data;
  const isExists = upload.isError && upload.error.code === 'skills.exists';
  const isInvalid = upload.isError && upload.error.code === 'skills.invalid';
  const canRetry = upload.isError && !!file && (upload.error.status === 0 || upload.error.status >= 500);
  const errorFindings = upload.isError ? (upload.error.findings ?? []) : [];
  const conflictName = isExists && typeof upload.error.details?.name === 'string' ? upload.error.details.name : '';

  useEffect(() => {
    if (done) doneRef.current?.focus({ preventScroll: true });
  }, [done]);

  function start(picked: File | undefined) {
    if (!picked || busy) return;
    setFile(picked);
    upload.mutate({ file: picked, overwrite: false });
  }

  function onDrop(event: DragEvent) {
    event.preventDefault();
    setDragging(false);
    start(event.dataTransfer.files?.[0]);
  }

  const skill = upload.data?.skill;
  const skillTitle = skill ? skill.display_title || skill.title || skill.name : '';

  return (
    <Dialog open={open} onOpenChange={next => { if (!next && !busy) onDone(); }}>
      <DialogContent
        size="lg"
        align="top"
        title={t('title')}
        description={!done ? t('hint') : undefined}
        onEscapeKeyDown={event => busy && event.preventDefault()}
        onInteractOutside={event => busy && event.preventDefault()}
      >
        {!done && (
          <div
            onDragOver={event => { event.preventDefault(); if (!busy) setDragging(true); }}
            onDragLeave={event => !event.currentTarget.contains(event.relatedTarget as Node | null) && setDragging(false)}
            onDrop={onDrop}
            className={`motion-fast flex flex-col items-center gap-2 rounded-lg border border-dashed px-4 py-6 text-center transition-colors ${
              dragging ? 'border-accent-fg bg-accent-soft' : 'border-line-strong'
            }`}
          >
            <Upload size={20} className="text-dim" aria-hidden />
            <p className="m-0 text-[13px] text-muted">{t('dropHint')}</p>
            <Button data-autofocus onClick={() => picker.current?.click()} disabled={busy}>{t('choose')}</Button>
            <input
              ref={picker}
              type="file"
              accept=".zip,application/zip"
              aria-label={t('choose')}
              disabled={busy}
              className="hidden"
              onChange={event => {
                const picked = event.target.files?.[0];
                event.target.value = '';
                start(picked);
              }}
            />
          </div>
        )}

        {busy && (
          <p role="status" className="m-0 flex items-center gap-2 text-[13px] text-muted">
            <Spinner />
            <span className="min-w-0 truncate">{t('uploading', { name: file?.name ?? '' })}</span>
          </p>
        )}

        {isExists && (
          <div className="ui-reveal flex flex-col gap-2.5">
            <p role="alert" className="m-0 rounded-lg border border-warn/40 bg-warn-soft px-3.5 py-2.5 text-[13px] leading-5 text-warn">
              {t('exists', { name: conflictName })}
            </p>
            {errorFindings.length > 0 && <FindingList findings={errorFindings} className="max-h-56 overflow-y-auto" />}
          </div>
        )}

        {isInvalid && (
          errorFindings.length > 0
            ? <FindingList findings={errorFindings} className="max-h-64 overflow-y-auto" />
            : <p role="alert" className="ui-reveal m-0 text-[13px] leading-5 text-bad">{upload.error.message}</p>
        )}

        {upload.isError && !isExists && !isInvalid && (
          <p role="alert" className="ui-reveal m-0 text-[13px] leading-5 text-bad">{upload.error.message}</p>
        )}

        {done && skill && (
          <div role="status" className="ui-reveal flex flex-col gap-3">
            <div className="flex flex-wrap items-center gap-2 rounded-lg border border-ok-line bg-ok-soft/60 px-3.5 py-2.5 text-[13px]">
              <Badge tone="ok">{t('success')}</Badge>
              <span className="font-semibold text-fg">{skillTitle}</span>
              {skillTitle !== skill.name && <code className="font-mono text-xs text-muted">{skill.name}</code>}
            </div>
            {upload.data.findings.length > 0 && <FindingList findings={upload.data.findings} className="max-h-64 overflow-y-auto" />}
          </div>
        )}

        <DialogFooter>
          {done ? (
            <Button ref={doneRef} variant="primary" onClick={onDone}>{t('done')}</Button>
          ) : (
            <>
              <Button onClick={onDone} disabled={busy}>{tc('cancel')}</Button>
              {isExists && file && (
                <Button variant="primary" disabled={busy} onClick={() => upload.mutate({ file, overwrite: true })}>
                  {t('overwrite')}
                </Button>
              )}
              {canRetry && file && (
                <Button variant="primary" disabled={busy} onClick={() => upload.mutate({ file, overwrite: upload.variables?.overwrite ?? false })}>
                  {tc('retry')}
                </Button>
              )}
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
