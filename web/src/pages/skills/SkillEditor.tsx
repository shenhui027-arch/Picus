import { Plus, X } from 'lucide-react';
import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import { useIsAdmin } from '../../lib/session';
import { Button, ConfirmDialog, Drawer, EmptyState, Field, Input, Tabs, TabsContent, TabsList, TabsTrigger, Textarea, Tooltip } from '../../ui';
import { useAssistantTools } from '../assistant/api';
import { MarkdownView } from '../knowledge/MarkdownView';
import { isValidSkillName, isValidToolName, lengthOf, limits, useSaveSkill, useSkill, type Finding, type Skill, type SkillInput } from './api';
import { FindingList } from './parts';

const emptyFindings: Finding[] = [];

function slugifySkillName(title: string): string {
  const slug = (title.toLowerCase().match(/[a-z0-9]+/g)?.join('-') ?? '').slice(0, limits.name).replace(/-+$/, '');
  return isValidSkillName(slug) ? slug : '';
}

/** Picks tool names from the platform's tools as toggles, and accepts typed ones the list does not have. */
function ToolPicker({ value, typed, error, onTypedChange, onAddTyped, onChange }: {
  value: string[]; typed: string; error?: string;
  onTypedChange: (typed: string) => void; onAddTyped: () => void; onChange: (tools: string[]) => void;
}) {
  const { t } = useTranslation('skills', { keyPrefix: 'editor' });
  const tools = useAssistantTools(true);
  const known = new Set((tools.data?.items ?? []).map(tool => tool.name));
  const extra = value.filter(name => !known.has(name));

  function toggle(name: string) {
    onChange(value.includes(name) ? value.filter(item => item !== name) : [...value, name]);
  }

  const chip = (active: boolean) => `motion-fast inline-flex h-7 items-center gap-1 rounded-md border px-2 font-mono text-xs transition-[background-color,border-color,color,scale] active:scale-[0.97]
    ${active ? 'border-accent/70 bg-accent-soft text-accent-text' : 'border-line-strong text-muted hover:border-line-strong hover:bg-panel-2 hover:text-fg'}`;

  return (
    <fieldset className="m-0 flex flex-col gap-2 border-0 p-0">
      <legend className="mb-1.5 p-0 text-[13px] font-medium">{t('tools')}</legend>
      {tools.isPending && <p role="status" className="text-xs text-dim">{t('toolsLoading')}</p>}
      {tools.isError && <p className="text-xs text-dim">{t('toolsFailed', { message: tools.error.message })}</p>}
      <div className="flex flex-wrap items-center gap-1.5">
        {tools.data?.items.map(tool => {
          const button = (
            <button type="button" aria-pressed={value.includes(tool.name)} onClick={() => toggle(tool.name)} className={chip(value.includes(tool.name))}>
              {tool.name}
            </button>
          );
          return tool.description ? <Tooltip key={tool.name} content={tool.description}>{button}</Tooltip> : <span key={tool.name}>{button}</span>;
        })}
        {extra.map(name => (
          <span key={name} className={chip(true)}>
            {name}
            <button type="button" aria-label={t('removeTool', { name })} onClick={() => toggle(name)} className="motion-fast -mr-0.5 rounded text-dim transition-colors hover:text-fg"><X size={13} aria-hidden /></button>
          </span>
        ))}
        <span className={`motion-fast inline-flex h-7 max-w-full items-center rounded-md border border-dashed pl-2 pr-0.5 transition-colors focus-within:border-accent-fg ${error ? 'border-bad' : 'border-line-strong'}`}>
          <input
            aria-label={t('typeToolLabel')} value={typed} onChange={event => onTypedChange(event.target.value)} placeholder={t('typeToolPlaceholder')}
            onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); onAddTyped(); } }}
            onBlur={() => {
              const candidate = typed.trim();
              if (candidate && isValidToolName(candidate) && (value.includes(candidate) || value.length < limits.tools)) onAddTyped();
            }}
            className="w-[200px] max-w-full min-w-0 border-0 bg-transparent font-mono text-xs text-fg outline-none placeholder:font-sans placeholder:text-dim"
          />
          <Tooltip content={t('addToolLabel')}>
            <button type="button" aria-label={t('addToolLabel')} onClick={onAddTyped} className="motion-fast inline-flex size-6 shrink-0 items-center justify-center rounded text-dim transition-colors hover:bg-panel-2 hover:text-fg">
              <Plus size={14} aria-hidden />
            </button>
          </Tooltip>
        </span>
      </div>
      {error && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{error}</p>}
    </fieldset>
  );
}

function SkillForm({ skill, categories, formID, onDirty, onSaved, onPending }: {
  skill?: Skill; categories: string[]; formID: string; onDirty: (dirty: boolean) => void; onSaved: (skill: Skill) => void;
  onPending: (state: { pending: boolean; tooLong: boolean; error: string }) => void;
}) {
  const { t } = useTranslation('skills', { keyPrefix: 'editor' });
  const { t: tc } = useTranslation('skills');
  const save = useSaveSkill(skill?.name);
  const [title, setTitle] = useState(skill?.title ?? '');
  const [name, setName] = useState(skill?.name ?? '');
  const [nameTouched, setNameTouched] = useState(false);
  const [description, setDescription] = useState(skill?.description ?? '');
  const [category, setCategory] = useState(skill?.category ?? '');
  const [tools, setTools] = useState<string[]>(skill?.tools ?? []);
  const [typed, setTyped] = useState('');
  const [toolError, setToolError] = useState('');
  const [instructions, setInstructions] = useState(skill?.instructions ?? '');
  const [tab, setTab] = useState<'edit' | 'preview'>('edit');
  const [tried, setTried] = useState(false);
  const categoryList = useId();
  const topRef = useRef<HTMLFormElement>(null);

  const trimmedName = name.trim();
  const tooLong = lengthOf(trimmedName) > limits.name || lengthOf(description) > limits.description || lengthOf(category) > limits.category || lengthOf(instructions) > limits.instructions;
  const invalidFindings =
    save.isError && save.error.code === 'skills.invalid' && save.error.findings ? save.error.findings : emptyFindings;
  const error = save.isError && !(save.error.code === 'skills.invalid' && invalidFindings.length > 0) ? save.error.message : '';

  // The buttons live in the drawer's footer, outside this form; tell it what they should show.
  useEffect(() => onPending({ pending: save.isPending, tooLong, error }), [save.isPending, tooLong, error, onPending]);
  useEffect(() => {
    if (invalidFindings.length === 0) return;
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    topRef.current?.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
  }, [invalidFindings]);

  const touch = <T,>(set: (value: T) => void) => (value: T) => { set(value); onDirty(true); };
  const over = (text: string, max: number) => (lengthOf(text) > max ? t('counter', { length: formatNumber(lengthOf(text)), max: formatNumber(max) }) : undefined);

  const serverNameInvalid = invalidFindings.some(item => item.level === 'error' && item.field === 'name') && save.variables?.name === trimmedName;
  const serverDescInvalid = invalidFindings.some(item => item.level === 'error' && item.field === 'description') && save.variables?.description === description.trim();

  const reserved = trimmedName === 'new' || trimmedName === 'upload';
  const nameError =
    over(trimmedName, limits.name) ??
    (reserved ? tc('fields.nameReserved') : undefined) ??
    (trimmedName && !isValidSkillName(trimmedName) ? tc('fields.nameHint') : undefined) ??
    (tried && !trimmedName ? t('required') : undefined);
  const descriptionError = over(description, limits.description) ?? (tried && !description.trim() ? t('required') : undefined);
  const instructionsError = over(instructions, limits.instructions) ?? (tried && !instructions.trim() ? t('required') : undefined);

  function addTyped() {
    const candidate = typed.trim();
    if (!candidate) {
      setTyped('');
      setToolError('');
      return;
    }
    if (!isValidToolName(candidate)) {
      setToolError(t('badToolName', { name: candidate }));
      return;
    }
    if (!tools.includes(candidate) && tools.length >= limits.tools) {
      setToolError(t('tooManyTools', { max: limits.tools }));
      return;
    }
    setToolError('');
    if (!tools.includes(candidate)) {
      setTools([...tools, candidate]);
      onDirty(true);
    }
    setTyped('');
  }

  function updateTools(next: string[]) {
    if (next.length > limits.tools) {
      setToolError(t('tooManyTools', { max: limits.tools }));
      return;
    }
    setToolError('');
    setTools(next);
    onDirty(true);
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    setTried(true);
    const candidate = typed.trim();
    if (candidate && !isValidToolName(candidate)) {
      setToolError(t('badToolName', { name: candidate }));
      return;
    }
    const mergedTools = candidate && !tools.includes(candidate) ? [...tools, candidate] : tools;
    const badExisting = mergedTools.find(item => !isValidToolName(item));
    if (badExisting) {
      setToolError(t('badToolName', { name: badExisting }));
      return;
    }
    if (mergedTools.length > limits.tools) {
      setToolError(t('tooManyTools', { max: limits.tools }));
      return;
    }
    if (candidate) {
      setTools(mergedTools);
      setTyped('');
    }
    setToolError('');
    if (!instructions.trim() && tab === 'preview') setTab('edit');
    if (tooLong || !trimmedName || !isValidSkillName(trimmedName) || !description.trim() || !instructions.trim()) return;
    const body: SkillInput = {
      name: trimmedName,
      title: title.trim(),
      description: description.trim(),
      category: category.trim(),
      tools: mergedTools,
      instructions: instructions.trim(),
    };
    save.mutate(body, { onSuccess: saved => { onDirty(false); onSaved(saved); } });
  }

  return (
    <form ref={topRef} id={formID} onSubmit={submit} noValidate className="flex min-h-full flex-col gap-4 px-6 py-5">
      {invalidFindings.length > 0 && <FindingList findings={invalidFindings} />}
      <div className="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
        <Field label={tc('fields.title')}>
          {control => (
            <Input
              {...control}
              data-autofocus
              value={title}
              onChange={event => {
                const next = event.target.value;
                setTitle(next);
                if (!skill && !nameTouched) setName(slugifySkillName(next));
                onDirty(true);
              }}
            />
          )}
        </Field>
        <Field label={tc('fields.name')} hint={tc('fields.nameHint')} error={nameError}>
          {control => (
            <Input
              {...control}
              aria-invalid={control['aria-invalid'] || serverNameInvalid || undefined}
              spellCheck={false}
              autoCapitalize="off"
              className="font-mono"
              value={name}
              onChange={event => {
                setName(event.target.value);
                setNameTouched(true);
                onDirty(true);
              }}
            />
          )}
        </Field>
      </div>
      <div className="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-[minmax(0,2.2fr)_minmax(0,1fr)]">
        <Field label={t('description')} error={descriptionError}>
          {control => (
            <Input
              {...control}
              aria-invalid={control['aria-invalid'] || serverDescInvalid || undefined}
              value={description}
              onChange={event => touch(setDescription)(event.target.value)}
            />
          )}
        </Field>
        <Field label={t('category')} error={over(category, limits.category)}>
          {control => (
            <>
              <Input {...control} list={categoryList} value={category} onChange={event => touch(setCategory)(event.target.value)} />
              <datalist id={categoryList}>{categories.map(item => <option key={item} value={item} />)}</datalist>
            </>
          )}
        </Field>
      </div>
      <ToolPicker
        value={tools} typed={typed} error={toolError || undefined}
        onTypedChange={value => { setTyped(value); setToolError(''); if (value.trim()) onDirty(true); }}
        onAddTyped={addTyped} onChange={updateTools}
      />
      <Tabs value={tab} onValueChange={value => setTab(value as 'edit' | 'preview')} className="flex min-h-[460px] flex-1 flex-col">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
          <span className="text-[13px] font-medium">{t('instructions')}</span>
          <span className="text-xs text-dim">{t('markdown')}</span>
          {instructionsError && <span role="alert" className="ui-reveal text-xs text-bad">{instructionsError}</span>}
          <TabsList aria-label={t('instructions')} className="ml-auto">
            <TabsTrigger value="edit">{t('tabEdit')}</TabsTrigger>
            <TabsTrigger value="preview">{t('tabPreview')}</TabsTrigger>
          </TabsList>
        </div>
        <TabsContent value="edit" className="flex min-h-0 flex-1 flex-col">
          <Textarea
            editor aria-label={t('instructions')} aria-invalid={!!instructionsError || undefined}
            value={instructions} onChange={event => touch(setInstructions)(event.target.value)}
            placeholder={t('instructionsPlaceholder')} spellCheck={false}
            className={`min-h-[420px] flex-1 ${instructionsError ? 'border-bad' : ''}`}
          />
        </TabsContent>
        <TabsContent value="preview" className="flex min-h-0 flex-1 flex-col">
          <div className="min-h-[420px] flex-1 rounded-lg border border-line bg-bg/40 px-5 py-4">
            {instructions.trim() ? <div className="max-w-[72ch]"><MarkdownView body={instructions} /></div> : <p className="text-[13px] text-dim">{t('previewEmpty')}</p>}
          </div>
        </TabsContent>
      </Tabs>
    </form>
  );
}

/** New skill (`name` undefined) or an edit of a user skill, in a wide drawer: the body is long Markdown. */
export function SkillEditor({ name, open, categories, onClose, onSaved }: {
  name?: string; open: boolean; categories: string[]; onClose: () => void; onSaved: (skill: Skill) => void;
}) {
  const { t } = useTranslation('skills', { keyPrefix: 'editor' });
  const { t: tc } = useTranslation('skills');
  const navigate = useNavigate();
  const isAdmin = useIsAdmin();
  const existing = useSkill(name, open);
  const formID = useId();
  const [dirty, setDirty] = useState(false);
  const [asking, setAsking] = useState(false);
  const [state, setState] = useState({ pending: false, tooLong: false, error: '' });

  const close = () => {
    if (state.pending) return;
    if (dirty) setAsking(true);
    else onClose();
  };

  const missing = existing.error instanceof ApiError && existing.error.status === 404;
  const ready = isAdmin && (name === undefined || (!existing.isError && existing.data && existing.data.source === 'user'));
  let notice: ReactNode = null;
  if (!isAdmin) {
    notice = (
      <EmptyState title={t('noPermissionTitle')} action={<Button size="sm" onClick={() => void navigate('/skills')}>{t('backToList')}</Button>}>
        {t('noPermissionBody')}
      </EmptyState>
    );
  } else if (name !== undefined && existing.isError) {
    notice = (
      <EmptyState
        tone="bad"
        title={missing ? tc('drawer.notFoundTitle') : tc('list.loadFailed')}
        action={missing ? <Button size="sm" onClick={() => void navigate('/skills')}>{t('backToList')}</Button> : <Button size="sm" onClick={() => void existing.refetch()}>{tc('retry')}</Button>}
      >
        {missing ? tc('drawer.notFoundBody') : existing.error.message}
      </EmptyState>
    );
  } else if (name !== undefined && !existing.data) {
    notice = (
      <div aria-hidden className="flex flex-col gap-3 px-6 py-5">
        {['w-1/2', 'w-full', 'w-3/4', 'w-full'].map((width, index) => (
          <span key={index} className={`ui-skeleton h-4 ${width} rounded`} />
        ))}
      </div>
    );
  } else if (existing.data?.source === 'builtin') {
    const builtinName = existing.data.name;
    notice = (
      <EmptyState
        title={tc('readonlyTitle')}
        action={<Button size="sm" onClick={() => void navigate(`/skills/${encodeURIComponent(builtinName)}`)}>{t('backToDetail')}</Button>}
      >
        {tc('readonlyBody')}
      </EmptyState>
    );
  }

  const editDisplayTitle = existing.data ? existing.data.display_title || existing.data.title || existing.data.name : '';
  let drawerTitle: string;
  if (!isAdmin) drawerTitle = t('noPermissionTitle');
  else if (name === undefined) drawerTitle = t('newTitle');
  else if (existing.isError) drawerTitle = missing ? tc('drawer.notFoundTitle') : tc('list.loadFailed');
  else drawerTitle = t('editTitle', { name: editDisplayTitle || name });

  return (
    <Drawer
      open={open} onClose={close} width="w-[min(960px,100vw)]"
      title={drawerTitle}
      footer={ready && (
        <>
          {state.error && <p role="alert" className="ui-reveal min-w-0 truncate text-[13px] text-bad">{state.error}</p>}
          {!state.error && state.tooLong && <p role="alert" className="ui-reveal min-w-0 truncate text-[13px] text-bad">{t('tooLong')}</p>}
          <div className="ml-auto flex gap-2">
            <Button disabled={state.pending} onClick={close}>{tc('cancel')}</Button>
            <Button type="submit" form={formID} variant="primary" aria-label={t('saveLabel')} disabled={state.pending || state.tooLong}>
              {state.pending ? t('saving') : t('save')}
            </Button>
          </div>
        </>
      )}
    >
      {notice}
      {ready && (
        <SkillForm
          key={existing.data?.name ?? 'new'} skill={existing.data} categories={categories} formID={formID}
          onDirty={setDirty} onPending={setState} onSaved={onSaved}
        />
      )}
      <ConfirmDialog
        open={asking} onOpenChange={next => { if (!state.pending) setAsking(next); }} title={t('discardTitle')} confirm={t('discard')}
        onConfirm={() => { setAsking(false); setDirty(false); onClose(); }}
      >
        {t('discardText')}
      </ConfirmDialog>
    </Drawer>
  );
}
