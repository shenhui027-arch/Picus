import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Button, ConfirmDialog, Dialog, DialogContent, DialogFooter, Field, Input, Spinner } from '../../ui';
import { cancelKnowledgeImport, getKnowledgeImport, getLatestKnowledgeImport, startKnowledgeImport, uploadKnowledgePack, type KnowledgeImportJob, type KnowledgeImportPlan } from './api';

function VectorPlan({ vectors }: { vectors: KnowledgeImportPlan['vectors'] }) {
  const { t } = useTranslation('knowledge');
  const reason = vectors.reason ? t(`pack.vectorReasons.${vectors.reason}`, { cosine: vectors.min_cosine.toFixed(4) }) : '';
  return <p className="text-muted">{vectors.decision === 'adopt' ? t('pack.vectorsAdopt', { percent: Math.round(vectors.adoptable_ratio * 100) }) : vectors.decision === 'none' ? t('pack.vectorsNone') : t('pack.vectorsDiscard', { reason })}{vectors.decision === 'adopt' && reason && ` · ${reason}`}</p>;
}

function Paths({ paths }: { paths: string[] }) {
  return <ul className="mt-2 flex max-h-32 list-none flex-col gap-1 overflow-y-auto p-0 font-mono text-xs text-muted">{paths.map(path => <li key={path} className="break-all">{path}</li>)}</ul>;
}

/** Pack import has its own preview and job lifecycle; document uploads keep their existing dialog. */
export function PackImportDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation('knowledge');
  const client = useQueryClient();
  const [file, setFile] = useState<File | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const [passphrase, setPassphrase] = useState('');
  const [snapshot, setSnapshot] = useState<KnowledgeImportJob | null>(null);
  const [busy, setBusy] = useState(false);
  const [restoring, setRestoring] = useState(true);
  const [error, setError] = useState('');
  const [mirror, setMirror] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const query = useQuery({
    queryKey: ['knowledge', 'import', snapshot?.id],
    queryFn: () => getKnowledgeImport(snapshot!.id),
    enabled: snapshot !== null,
    refetchInterval: query => query.state.data?.state === 'running' ? 1000 : false,
    retry: false,
  });
  const job = query.data ?? snapshot;
  const checked = job?.state === 'checked';
  const running = job?.state === 'running';
  const plan = job?.plan;
  const state = job?.state;

  useEffect(() => {
    let active = true;
    void getLatestKnowledgeImport().then(async job => {
      if (!active || !job) return;
      await client.cancelQueries({ queryKey: ['knowledge', 'import', job.id] });
      if (!active) return;
      client.setQueryData(['knowledge', 'import', job.id], job);
      setSnapshot(job);
    }).catch(error => {
      if (active) setError(error instanceof Error ? error.message : String(error));
    }).finally(() => {
      if (active) setRestoring(false);
    });
    return () => { active = false; };
  }, [client]);

  useEffect(() => {
    if (state && state !== 'checked' && state !== 'running') void client.invalidateQueries({ queryKey: ['knowledge'], predicate: query => query.queryKey[1] !== 'import' });
  }, [state, client]);

  async function remember(job: KnowledgeImportJob) {
    // A preview request already in flight must not replace a newly started job with "checked".
    await client.cancelQueries({ queryKey: ['knowledge', 'import', job.id] });
    client.setQueryData(['knowledge', 'import', job.id], job);
    setSnapshot(job);
  }

  async function act(action: () => Promise<KnowledgeImportJob>, close = false) {
    setBusy(true);
    setError('');
    try {
      await remember(await action());
      setConfirming(false);
      if (close) onClose();
    } catch (error) {
      setError(error instanceof Error ? error.message : t('pack.failed'));
    } finally {
      setBusy(false);
    }
  }

  function close() {
    if (busy) return;
    if (job && checked) void act(async () => {
      try {
        return await cancelKnowledgeImport(job.id);
      } catch (error) {
        // An expired preview or an import that just finished should not trap the dialog open.
        if (error instanceof ApiError && error.status === 404) return job;
        if (error instanceof ApiError && error.status === 409) {
          const current = await getKnowledgeImport(job.id);
          if (current.state !== 'checked' && current.state !== 'running') return current;
        }
        throw error;
      }
    }, true);
    else onClose();
  }

  return (
    <>
      <Dialog open onOpenChange={open => !open && close()}>
        <DialogContent size="lg" title={t('pack.importTitle')}>
          <div className="flex flex-col gap-3 text-[13px] leading-5" aria-live="polite">
            {restoring && <Spinner />}
            {!job && !restoring && (
              <>
                <Field label={t('pack.file')}>{control => (
                  <div className="flex min-w-0 items-center gap-3">
                    <input ref={picker} {...control} type="file" accept=".tar.gz,.tgz,application/gzip" className="hidden" onChange={event => setFile(event.target.files?.[0] ?? null)} />
                    <Button disabled={busy} onClick={() => picker.current?.click()}>{t('pack.choose')}</Button>
                    <span className={`min-w-0 truncate text-[13px] ${file ? 'font-mono text-fg' : 'text-dim'}`}>{file ? file.name : t('pack.noFile')}</span>
                  </div>
                )}</Field>
                <Field label={t('pack.passphrase')}>{control => <Input {...control} type="password" autoComplete="off" value={passphrase} onChange={event => setPassphrase(event.target.value)} disabled={busy} />}</Field>
              </>
            )}
            {checked && plan && (
              <div className="ui-reveal flex flex-col gap-3">
                <p className="font-medium">{t('pack.planDocuments', plan.documents)}</p>
                <VectorPlan vectors={plan.vectors} />
                {plan.documents.conflict > 0 && (
                  <details><summary className="cursor-pointer text-warn">{t('pack.conflictPaths', { count: plan.documents.conflict })}</summary><Paths paths={plan.documents.conflict_paths} /></details>
                )}
                {plan.repos.length > 0 && <div className="flex flex-col gap-1 rounded-lg border border-line p-3">{plan.repos.map(repo => <p key={repo.name}>{repo.name} · {t(`pack.repoDecision.${repo.decision}`)} · {t('pack.repoFiles', { count: repo.files })}{repo.vector_enabled && <span className="text-warn"> · {t('pack.repoVector')}</span>}</p>)}</div>}
                {plan.mirror.count > 0 && (
                  <div>
                    <label className="flex items-center gap-2"><input type="checkbox" checked={mirror} disabled={busy} className="accent-accent" onChange={event => setMirror(event.target.checked)} />{t('pack.mirror')}</label>
                    {mirror && <div className="ui-reveal mt-2 rounded-lg border border-bad-line bg-bad-soft p-3"><p>{t('pack.mirrorCount', { count: plan.mirror.count })}</p><Paths paths={plan.mirror.paths} /><p className="mt-2 text-bad-text">{t('pack.permanentDelete')}</p></div>}
                  </div>
                )}
              </div>
            )}
            {running && job && (
              <div className="ui-reveal flex flex-col gap-2" role="status">
                <progress aria-label={t('pack.importing')} className="h-2 w-full accent-accent" value={job.progress.done} max={Math.max(1, job.progress.total)} />
                <p className="tabular-nums">{job.progress.done} / {job.progress.total}</p>
                <p className="break-all font-mono text-xs text-muted">{job.progress.current_path}</p>
              </div>
            )}
            {job && !checked && !running && (
              <div className="ui-reveal flex flex-col gap-2" role="status">
                <p className="font-medium">{t(`pack.state.${job.state}`)}</p>
                {job.result && <>
                  <p>{t('pack.resultDocuments', job.result)}</p>
                  {job.result.failures?.length ? (
                    <details>
                      <summary className="cursor-pointer text-bad-text">{t('pack.failurePaths', { count: job.result.failed })}</summary>
                      <ul className="mt-2 flex max-h-32 list-none flex-col gap-1 overflow-y-auto p-0 text-xs text-muted">
                        {job.result.failures.map(failure => <li key={failure.path} className="break-all"><span className="font-mono">{failure.path}</span> · {failure.error}</li>)}
                      </ul>
                    </details>
                  ) : null}
                  <p>{t('pack.resultOther', job.result)}</p>
                  <p className="text-muted">{t('pack.resultVectors', { decision: t(`pack.vectorDecision.${job.result.vectors_decision}`) })}</p>
                </>}
              </div>
            )}
            {(error || job?.error || query.error) && <p role="alert" className="ui-reveal text-bad-text">{error || job?.error || query.error?.message}</p>}
          </div>
          <DialogFooter>
            {!job ? <><Button disabled={busy} onClick={close}>{t('pack.cancel')}</Button><Button variant="primary" disabled={busy || restoring || !file} onClick={() => file && void act(() => uploadKnowledgePack(file, passphrase))}>{busy && <Spinner />}{t(busy ? 'pack.checking' : 'pack.upload')}</Button></>
              : <><Button disabled={busy} onClick={close}>{t(checked ? 'pack.cancel' : running ? 'pack.close' : 'pack.done')}</Button>{running && <Button disabled={busy} onClick={() => void act(() => cancelKnowledgeImport(job.id))}>{t('pack.cancelImport')}</Button>}{checked && <Button variant="primary" disabled={busy} onClick={() => mirror ? setConfirming(true) : void act(() => startKnowledgeImport(job.id, false))}>{busy && <Spinner />}{t('pack.start')}</Button>}</>}
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <ConfirmDialog open={confirming} onOpenChange={setConfirming} title={t('pack.mirrorCount', { count: plan?.mirror.count ?? 0 })} confirm={t('pack.start')} pending={busy} onConfirm={() => job && void act(() => startKnowledgeImport(job.id, true))}>
        {t('pack.permanentDelete')}
      </ConfirmDialog>
    </>
  );
}
