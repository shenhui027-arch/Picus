import { Plus, X } from 'lucide-react';
import { useEffect, useId, useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Button, ConfirmDialog, Drawer, EmptyState, Field, Input, Tabs, TabsContent, TabsList, TabsTrigger, Textarea, Tooltip } from '../../ui';
import { useAssistantTools } from '../assistant/api';
import { MarkdownView } from '../knowledge/MarkdownView';
import { isValidToolName, lengthOf, limits, useSaveSkill, useSkill, type Skill, type SkillInput } from './api';
import { useIsAdmin } from './parts';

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
  const save = useSaveSkill(skill?.id);
  const [name, setName] = useState(skill?.name ?? '');
  const [description, setDescription] = useState(skill?.description ?? '');
  const [category, setCategory] = useState(skill?.category ?? '');
  const [tools, setTools] = useState<string[]>(skill?.tools ?? []);
  const [typed, setTyped] = useState('');
  const [toolError, setToolError] = useState('');
  const [instructions, setInstructions] = useState(skill?.instructions ?? '');
  const [tab, setTab] = useState<'edit' | 'preview'>('edit');
  const [tried, setTried] = useState(false);
  const categoryList = useId();

  const tooLong = lengthOf(name) > limits.name || lengthOf(description) > limits.description || lengthOf(category) > limits.category || lengthOf(instructions) > limits.instructions;
  const error = save.isError ? save.error.message : '';
  // The buttons live in the drawer's footer, outside this form; tell it what they should show.
  useEffect(() => onPending({ pending: save.isPending, tooLong, error }), [save.isPending, tooLong, error, onPending]);
  const touch = <T,>(set: (value: T) => void) => (value: T) => { set(value); onDirty(true); };
  const over = (text: string, max: number) => (lengthOf(text) > max ? t('counter', { length: formatNumber(lengthOf(text)), max: formatNumber(max) }) : undefined);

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
    if (tooLong || !name.trim() || !description.trim() || !instructions.trim()) return;
    const body: SkillInput = { name: name.trim(), description: description.trim(), category: category.trim(), instructions: instructions.trim(), tools: mergedTools };
    save.mutate(body, { onSuccess: saved => { onDirty(false); onSaved(saved); } });
  }

  const instructionsError = over(instructions, limits.instructions) ?? (tried && !instructions.trim() ? t('required') : undefined);

  return (
    <form id={formID} onSubmit={submit} noValidate className="flex min-h-full flex-col gap-4 px-6 py-5">
      <div className="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
        <Field label={t('name')} error={over(name, limits.name) ?? (tried && !name.trim() ? t('required') : undefined)}>
          {control => <Input {...control} data-autofocus value={name} onChange={event => touch(setName)(event.target.value)} />}
        </Field>
        <Field label={t('category')} error={over(category, limits.category)}>
          {control => (
            <>
              <Input {...control} list={categoryList} value={category} onChange={event => touch(setCategory)(event.target.value)} />
              <datalist id={categoryList}>{categories.map(item => <option key={item} value={item} />)}</datalist>
            </>
          )}
        </Field>
        <div className="sm:col-span-2">
          <Field label={t('description')} error={over(description, limits.description) ?? (tried && !description.trim() ? t('required') : undefined)}>
            {control => <Input {...control} value={description} onChange={event => touch(setDescription)(event.target.value)} />}
          </Field>
        </div>
        <div className="sm:col-span-2">
          <ToolPicker
            value={tools} typed={typed} error={toolError || undefined}
            onTypedChange={value => { setTyped(value); setToolError(''); if (value.trim()) onDirty(true); }}
            onAddTyped={addTyped} onChange={updateTools}
          />
        </div>
      </div>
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

/** New skill (`id` undefined) or an edit of a custom one, in a wide drawer: the body is long Markdown. */
export function SkillEditor({ id, open, categories, onClose, onSaved }: {
  id?: string; open: boolean; categories: string[]; onClose: () => void; onSaved: (skill: Skill) => void;
}) {
  const { t } = useTranslation('skills', { keyPrefix: 'editor' });
  const { t: tc } = useTranslation('skills');
  const isAdmin = useIsAdmin();
  const existing = useSkill(id);
  const formID = useId();
  const [dirty, setDirty] = useState(false);
  const [asking, setAsking] = useState(false);
  const [state, setState] = useState({ pending: false, tooLong: false, error: '' });

  const close = () => (dirty ? setAsking(true) : onClose());
  const ready = isAdmin && (id === undefined || (existing.data && !existing.data.builtin));
  let notice: ReactNode = null;
  if (!isAdmin) notice = <EmptyState title={t('noPermissionTitle')}>{t('noPermissionBody')}</EmptyState>;
  else if (id !== undefined && existing.isPending) notice = null;
  else if (id !== undefined && existing.isError) notice = <EmptyState tone="bad" title={tc('list.loadFailed')} action={<Button size="sm" onClick={() => void existing.refetch()}>{tc('retry')}</Button>}>{existing.error.message}</EmptyState>;
  else if (existing.data?.builtin) notice = <EmptyState title={t('builtinLockedTitle')}>{t('builtinLockedBody')}</EmptyState>;

  return (
    <Drawer
      open={open} onClose={close} width="w-[min(960px,100vw)]"
      title={id === undefined ? t('newTitle') : existing.data ? t('editTitle', { name: existing.data.name }) : ' '}
      footer={ready && (
        <>
          {state.error && <p role="alert" className="ui-reveal min-w-0 truncate text-[13px] text-bad">{state.error}</p>}
          {!state.error && state.tooLong && <p role="alert" className="ui-reveal min-w-0 truncate text-[13px] text-bad">{t('tooLong')}</p>}
          <div className="ml-auto flex gap-2">
            <Button onClick={close}>{tc('cancel')}</Button>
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
          key={existing.data?.id ?? 'new'} skill={existing.data} categories={categories} formID={formID}
          onDirty={setDirty} onPending={setState} onSaved={onSaved}
        />
      )}
      <ConfirmDialog
        open={asking} onOpenChange={setAsking} title={t('discardTitle')} confirm={t('discard')}
        onConfirm={() => { setAsking(false); setDirty(false); onClose(); }}
      >
        {t('discardText')}
      </ConfirmDialog>
    </Drawer>
  );
}
