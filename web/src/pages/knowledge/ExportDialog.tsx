import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, DialogFooter, Field, Input, Spinner, Switch } from '../../ui';
import { exportKnowledgePack, importTypes, useRepos, useVectorIndex, type DocType } from './api';

const types = importTypes.filter(type => type !== 'case');

export function ExportDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation('knowledge');
  const repos = useRepos();
  const index = useVectorIndex();
  const active = index.data?.spaces.some(space => space.state === 'active') ?? false;
  const [selected, setSelected] = useState<DocType[]>(types);
  const [paths, setPaths] = useState('');
  const [sources, setSources] = useState<string[]>([]);
  const [vectors, setVectors] = useState(active);
  const [passphrase, setPassphrase] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const vectorChanged = useRef(false);

  useEffect(() => {
    if (!vectorChanged.current) setVectors(active);
  }, [active]);

  async function submit() {
    setError('');
    setBusy(true);
    try {
      await exportKnowledgePack({ types: selected, path_prefix: paths, repos: sources, vectors: vectors && active, passphrase });
      onClose();
    } catch (error) {
      setError(error instanceof Error ? error.message : t('pack.failed'));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open onOpenChange={open => !open && !busy && onClose()}>
      <DialogContent title={t('pack.exportTitle')} onInteractOutside={event => event.preventDefault()}>
        <div className="flex flex-col gap-4 text-[13px]">
          <fieldset disabled={busy} className="flex flex-wrap gap-3">
            <legend className="mb-2 font-medium">{t('pack.types')}</legend>
            {types.map(type => (
              <label key={type} className="flex items-center gap-1.5">
                <input type="checkbox" className="accent-accent" checked={selected.includes(type)} onChange={event => setSelected(current => event.target.checked ? [...current, type] : current.filter(value => value !== type))} />
                {t(`type.${type}`)}
              </label>
            ))}
          </fieldset>
          <Field label={t('pack.pathPrefix')}>{control => <Input {...control} value={paths} onChange={event => setPaths(event.target.value)} disabled={busy} />}</Field>
          {!!repos.data?.items.length && (
            <fieldset disabled={busy}>
              <legend className="mb-2 font-medium">{t('repos.title')}</legend>
              <div className="flex max-h-40 flex-col gap-2 overflow-y-auto rounded-lg border border-line p-3">
                {repos.data.items.map(repo => (
                  <label key={repo.id} className="flex items-center gap-2">
                    <input type="checkbox" className="accent-accent" checked={sources.includes(repo.name)} onChange={event => setSources(current => event.target.checked ? [...current, repo.name] : current.filter(name => name !== repo.name))} />
                    <span className="break-all">{repo.name}</span>
                  </label>
                ))}
              </div>
            </fieldset>
          )}
          <label className="flex items-center justify-between gap-3">
            {t('pack.includeVectors')}
            <Switch aria-label={t('pack.includeVectors')} checked={vectors && active} disabled={busy || !active} onCheckedChange={value => { vectorChanged.current = true; setVectors(value); }} />
          </label>
          <Field label={t('pack.passphrase')}>{control => <Input {...control} type="password" autoComplete="off" value={passphrase} onChange={event => setPassphrase(event.target.value)} disabled={busy} />}</Field>
          {(error || repos.isError || index.isError) && <p role="alert" className="ui-reveal text-bad-text">{error || repos.error?.message || index.error?.message}</p>}
        </div>
        <DialogFooter>
          <Button disabled={busy} onClick={onClose}>{t('pack.cancel')}</Button>
          <Button variant="primary" disabled={busy || selected.length === 0 || repos.isPending || repos.isError || index.isPending || index.isError} onClick={() => void submit()}>
            {busy && <Spinner />}{t(busy ? 'pack.exporting' : 'pack.export')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
