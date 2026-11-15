import type { TFunction } from 'i18next';
import { CheckCircle2, ChevronRight } from 'lucide-react';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Button, Dialog, DialogContent, Field, InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, Switch, Textarea } from '../../ui';
import { useEmbedding } from '../llm/api';
import { shortCommit, useCheckRepo, useSaveRepo, type Repo, type RepoDefaults } from './api';
import { RepoReason } from './common';

const intervals = [0, 15, 60, 360, 1440];

/** How often a source syncs, in words: by hand only, every N minutes or hours, or daily. */
export function intervalLabel(t: TFunction<'knowledge'>, minutes: number): string {
  if (minutes <= 0) return t('repos.interval.manual');
  if (minutes === 1440) return t('repos.interval.daily');
  if (minutes === 60) return t('repos.interval.hourly');
  if (minutes % 60 === 0) return t('repos.interval.hours', { count: minutes / 60 });
  return t('repos.interval.minutes', { count: minutes });
}

/** One item per line, or comma separated. */
function parseList(text: string): string[] {
  return text.split(/[\n,]/).map(item => item.trim()).filter(Boolean);
}

/** The repository's own name from its address (`…/group/name.git` → `name`), offered as the source name. */
function nameFromUrl(url: string): string {
  const last = url.trim().replace(/\/+$/, '').split('/').pop() ?? '';
  return last.replace(/\.git$/i, '');
}

/** Protocol, host and port (the default port is left out); null when the address cannot be parsed. */
function originOf(url: string): string | null {
  try {
    return new URL(url.trim()).origin;
  } catch {
    return null;
  }
}

/** The stored token is only ever used for the server it was saved for. */
function sameServer(a: string, b: string): boolean {
  const first = originOf(a);
  return first !== null && first === originOf(b);
}

type FieldName = 'name' | 'url' | 'branch' | 'version' | 'token' | 'scope' | 'interval';


/** The field a save error belongs to; anything else (a failed connection) is shown under the form. */
const errorField: Record<string, FieldName> = {
  'knowledge.repo_name_invalid': 'name',
  'knowledge.repo_name_taken': 'name',
  'knowledge.repo_url_invalid': 'url',
  'knowledge.repo_branch_invalid': 'branch',
  'knowledge.repo_version_invalid': 'version',
  'knowledge.repo_version_not_found': 'version',
  'knowledge.repo_token_invalid': 'token',
  'knowledge.repo_token_needs_https': 'token',
  'knowledge.repo_rules_invalid': 'scope',
  'knowledge.repo_extensions_required': 'scope',
  'knowledge.repo_interval_invalid': 'interval',
};

/**
 * Adds a repository source, or edits one. The stored token is never shown: an empty token keeps
 * it, unless "remove" is ticked. "Test connection" reaches the repository with what is filled in.
 */
export function RepoDialog({ repo, defaults, onClose }: { repo?: Repo; defaults: RepoDefaults; onClose: () => void }) {
  const { t } = useTranslation('knowledge');
  const check = useCheckRepo();
  const save = useSaveRepo(repo?.id ?? null);
  const [url, setUrl] = useState(repo?.url ?? '');
  const [branch, setBranch] = useState(repo?.branch ?? 'main');
  const [version, setVersion] = useState(repo?.version ?? '');
  // The tags of the last test (listed even when the version in use is gone), kept while one is chosen.
  const [tags, setTags] = useState<string[]>([]);
  const [notes, setNotes] = useState((repo?.notes_paths ?? defaults.notes_paths).join('\n'));
  const [token, setToken] = useState('');
  const [clearToken, setClearToken] = useState(false);
  const [name, setName] = useState(repo?.name ?? '');
  const [interval, setIntervalMinutes] = useState(repo?.interval_minutes ?? defaults.interval_minutes);
  const [include, setInclude] = useState(repo?.include_paths.join('\n') ?? '');
  const [exclude, setExclude] = useState((repo?.exclude_paths ?? defaults.exclude_paths).join('\n'));
  const [extensions, setExtensions] = useState((repo?.extensions ?? defaults.extensions).join(', '));
  const [scopeOpen, setScopeOpen] = useState(false);
  const [vector, setVector] = useState(repo?.vector_enabled ?? false);
  const embedding = useEmbedding();
  const vectorHost = embedding.data?.model_id != null ? embedding.data.host : '';

  const saveError = save.error instanceof ApiError ? save.error : null;
  const field = saveError?.code ? errorField[saveError.code] : undefined;
  const fieldError = (which: FieldName) => (field === which ? saveError?.message : undefined);
  const formError = save.error && !field ? save.error : null;
  const formDetail = typeof saveError?.details?.detail === 'string' ? saveError.details.detail : '';
  const showScope = scopeOpen || field === 'scope';
  const derivedName = nameFromUrl(url);
  const insecure = url.trim().toLowerCase().startsWith('http://');
  const keepsToken = !!repo?.has_token && sameServer(url, repo.url);
  const includeCount = parseList(include).length;
  const options = intervals.includes(interval) ? intervals : [...intervals, interval].sort((a, b) => a - b);

  // A result belongs to what was tested; changing where to connect drops it.
  function connection<T>(set: (value: T) => void) {
    return (value: T) => {
      set(value);
      check.reset();
    };
  }

  function test() {
    const usesStored = !!repo && keepsToken && !insecure && token === '' && !clearToken;
    check.mutate(
      {
        url: url.trim(), branch: branch.trim(), ...(version ? { version } : {}), ...(token && !insecure ? { token } : {}), ...(repo && usesStored ? { id: repo.id } : {}),
        include_paths: parseList(include), exclude_paths: parseList(exclude), extensions: parseList(extensions), notes_paths: parseList(notes),
      },
      { onSuccess: result => result.tags && setTags(result.tags) },
    );
  }

  // Editing a source checks it at once, which lists its tags for the version select.
  const checkedOnOpen = useRef(false);
  useEffect(() => {
    if (!repo || checkedOnOpen.current) return;
    checkedOnOpen.current = true;
    test();
  });

  function submit(event: FormEvent) {
    event.preventDefault();
    save.mutate(
      {
        name: name.trim() || derivedName,
        url: url.trim(),
        branch: branch.trim(),
        version,
        notes_paths: parseList(notes),
        ...(token && !clearToken && !insecure ? { token } : {}),
        ...(repo && clearToken && !insecure ? { clear_token: true } : {}),
        include_paths: parseList(include),
        exclude_paths: parseList(exclude),
        extensions: parseList(extensions),
        interval_minutes: interval,
        vector_enabled: vector,
      },
      { onSuccess: onClose },
    );
  }

  const busy = save.isPending;

  return (
    // Closing is refused while saving, so the outcome is never lost.
    <Dialog open onOpenChange={open => !open && !busy && onClose()}>
      <DialogContent
        size="lg"
        align="top"
        title={repo ? t('repos.form.editTitle', { name: repo.name }) : t('repos.form.addTitle')}
        onEscapeKeyDown={event => busy && event.preventDefault()}
        onInteractOutside={event => busy && event.preventDefault()}
      >
        <form onSubmit={submit} className="grid gap-x-4 gap-y-3 sm:grid-cols-2">
          <div className="sm:col-span-2">
            <Field label={t('repos.form.url')} error={fieldError('url')}>
              {control => (
                <Input
                  {...control} data-autofocus required type="url" inputMode="url" autoComplete="off" spellCheck={false} placeholder="https://"
                  value={url} onChange={event => connection(setUrl)(event.target.value)} className="font-mono text-xs"
                />
              )}
            </Field>
          </div>
          <Field label={t('repos.form.branch')} error={fieldError('branch')}>
            {control => <Input {...control} required autoComplete="off" spellCheck={false} value={branch} onChange={event => connection(setBranch)(event.target.value)} className="font-mono text-xs" />}
          </Field>
          <Field label={<span className="inline-flex items-center gap-1">{t('repos.form.version')}<InfoTip>{t('repos.form.versionTip')}</InfoTip></span>} error={fieldError('version')}>
            {control => (
              <>
                {/* Typed or picked: a tag not among the listed ones is checked against the server on test and save. */}
                <Input
                  {...control} list="repo-version-tags" autoComplete="off" spellCheck={false} value={version} placeholder={t('repos.form.versionBranch')}
                  onChange={event => connection(setVersion)(event.target.value.trim())} className="font-mono text-xs"
                />
                <datalist id="repo-version-tags">{tags.map(tag => <option key={tag} value={tag} />)}</datalist>
              </>
            )}
          </Field>
          <div className="flex flex-col gap-2">
            <Field label={<span className="inline-flex items-center gap-1">{t('repos.form.token')}<InfoTip>{t('repos.form.tokenTip')}</InfoTip></span>} error={fieldError('token')}>
              {control => (
                <Input
                  {...control} type="password" autoComplete="new-password" value={insecure ? '' : token} disabled={clearToken || insecure}
                  onChange={event => connection(setToken)(event.target.value)} placeholder={insecure ? t('repos.form.tokenHttp') : keepsToken ? t('repos.form.tokenKeep') : repo?.has_token ? t('repos.form.tokenMoved') : ''}
                />
              )}
            </Field>
            {keepsToken && (
              <label className={`inline-flex items-center gap-2 text-[13px] ${insecure ? 'text-dim' : ''}`}>
                <input type="checkbox" checked={clearToken && !insecure} disabled={insecure} onChange={event => connection(setClearToken)(event.target.checked)} className="accent-accent" />
                {t('repos.form.clearToken')}
              </label>
            )}
          </div>
          <Field label={t('repos.form.name')} error={fieldError('name')}>
            {control => <Input {...control} autoComplete="off" value={name} placeholder={derivedName} onChange={event => setName(event.target.value)} />}
          </Field>
          <Field label={t('repos.form.interval')} error={fieldError('interval')}>
            {control => (
              <Select value={String(interval)} onValueChange={value => setIntervalMinutes(Number(value))}>
                <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                <SelectContent>{options.map(value => <SelectItem key={value} value={String(value)}>{intervalLabel(t, value)}</SelectItem>)}</SelectContent>
              </Select>
            )}
          </Field>

          <div className="sm:col-span-2">
            <button
              type="button"
              aria-expanded={showScope}
              onClick={() => setScopeOpen(!showScope)}
              className="motion-fast -mx-1 flex items-center gap-1.5 rounded-md px-1 py-0.5 text-[13px] font-medium transition-colors hover:bg-panel-2"
            >
              <ChevronRight size={14} aria-hidden className={`motion-fast transition-transform ${showScope ? 'rotate-90' : ''}`} />
              {t('repos.form.scope')}
              <span className="font-normal text-dim">
                {includeCount > 0 ? t('repos.form.scopePaths', { count: includeCount }) : t('repos.form.scopeAll')} · {t('repos.form.scopeTypes', { count: parseList(extensions).length })}
              </span>
            </button>
          </div>
          {showScope && (
            <div className="ui-reveal grid gap-x-4 gap-y-3 sm:col-span-2 sm:grid-cols-2">
              <Field label={<span className="inline-flex items-center gap-1">{t('repos.form.include')}<InfoTip>{t('repos.form.listTip')}</InfoTip></span>}>
                {control => <Textarea {...control} rows={3} spellCheck={false} value={include} placeholder={t('repos.form.includePlaceholder')} onChange={event => setInclude(event.target.value)} className="font-mono text-xs" />}
              </Field>
              <Field label={t('repos.form.exclude')}>
                {control => <Textarea {...control} rows={3} spellCheck={false} value={exclude} onChange={event => setExclude(event.target.value)} className="font-mono text-xs" />}
              </Field>
              <div className="sm:col-span-2">
                <Field label={t('repos.form.extensions')} error={fieldError('scope')}>
                  {control => <Textarea {...control} rows={2} spellCheck={false} value={extensions} onChange={event => setExtensions(event.target.value)} className="font-mono text-xs" />}
                </Field>
              </div>
              {version && (
                <div className="ui-reveal sm:col-span-2">
                  <Field label={<span className="inline-flex items-center gap-1">{t('repos.form.notes')}<InfoTip>{t('repos.form.notesTip')}</InfoTip></span>}>
                    {control => <Textarea {...control} rows={2} spellCheck={false} value={notes} onChange={event => setNotes(event.target.value)} className="font-mono text-xs" />}
                  </Field>
                </div>
              )}
            </div>
          )}

          <div className="flex flex-col gap-1.5 sm:col-span-2">
            <div className="flex items-center gap-2">
              <label htmlFor="repo-vector" className="text-[13px] font-medium">{t('repos.form.vector')}</label>
              <Switch id="repo-vector" className="ml-auto" checked={vector} onCheckedChange={setVector} />
            </div>
            {vector && (
              <p role="status" className="ui-reveal text-[13px] leading-5 text-warn">
                {vectorHost ? t('repos.form.vectorWarnHost', { host: vectorHost }) : t('repos.form.vectorWarn')}
              </p>
            )}
          </div>

          {formError && (
            <p role="alert" className="ui-reveal text-[13px] leading-5 text-bad-text sm:col-span-2">
              {formError.message}
              {formDetail && <span className="ml-1.5 break-all font-mono text-[11px] opacity-75">{formDetail}</span>}
            </p>
          )}

          <div className="mt-1 flex flex-wrap items-center gap-2 sm:col-span-2">
            <Button type="button" disabled={!url.trim() || !branch.trim() || check.isPending} onClick={test}>{t('repos.form.test')}</Button>
            <span role="status" className="min-w-0 flex-1 text-[13px] leading-5">
              {check.isPending && <span className="inline-flex items-center gap-1.5 text-muted"><Spinner />{t('repos.form.testing')}</span>}
              {check.data?.ok === true && (
                <span className="ui-reveal inline-flex items-center gap-1.5 text-ok">
                  <CheckCircle2 size={14} aria-hidden />
                  {t('repos.form.testOk')}
                  <span title={check.data.commit} className="font-mono text-xs text-muted">{shortCommit(check.data.commit)}</span>
                </span>
              )}
              {check.data?.ok === false && <RepoReason code={check.data.code} detail={check.data.detail} className="ui-reveal block text-bad-text" />}
              {check.isError && <span className="ui-reveal block text-bad-text">{check.error.message}</span>}
              {check.data?.ok === true && check.data.estimate && check.data.estimate.files > check.data.estimate.limit && (
                <span className="ui-reveal mt-0.5 block text-warn">
                  {t('repos.form.estimateOver', { files: check.data.estimate.files, limit: check.data.estimate.limit })}
                  <button type="button" onClick={() => setScopeOpen(true)} className="motion-fast ml-1.5 font-medium underline decoration-dotted underline-offset-2 transition-colors hover:text-fg">
                    {t('repos.form.estimateNarrow')}
                  </button>
                </span>
              )}
            </span>
            <Button type="button" onClick={onClose} disabled={busy}>{t('repos.form.cancel')}</Button>
            <Button type="submit" variant="primary" disabled={busy || !url.trim() || !branch.trim()}>
              {busy && <Spinner />}
              {busy ? t('repos.form.saving') : t('repos.form.save')}
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}
