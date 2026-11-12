import { Plus, X } from 'lucide-react';
import { useEffect, useId, useState, type FormEvent, type ReactNode } from 'react';
import { Button, EmptyState } from '../../ui';
import { Drawer } from '../../ui/Drawer';
import { useAssistantTools } from '../assistant/api';
import { MarkdownView } from '../knowledge/MarkdownView';
import { Confirm, ease } from '../mcp/parts';
import { lengthOf, limits, useSaveSkill, useSkill, type Skill, type SkillInput } from './api';
import { inputClass, useCanOperate } from './parts';
import { strings as s } from './strings';

function Field({ label, count, max, children }: { label: string; count?: number; max?: number; children: (props: { id: string }) => ReactNode }) {
  const id = useId();
  const over = count !== undefined && max !== undefined && count > max;
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline gap-2">
        <label htmlFor={id} className="text-[13px] font-medium text-muted">{label}</label>
        {over && <span role="alert" className="ml-auto text-xs text-bad">{s.counter(count, max)}</span>}
      </div>
      {children({ id })}
    </div>
  );
}

/** Picks tool names from the platform's tools as toggles, and accepts typed ones the list does not have. */
function ToolPicker({ value, onChange }: { value: string[]; onChange: (tools: string[]) => void }) {
  const tools = useAssistantTools(true);
  const [typed, setTyped] = useState('');
  const known = new Set((tools.data?.items ?? []).map(tool => tool.name));
  const extra = value.filter(name => !known.has(name));

  function toggle(name: string) {
    onChange(value.includes(name) ? value.filter(item => item !== name) : [...value, name]);
  }
  function add() {
    const name = typed.trim();
    if (name && !value.includes(name)) onChange([...value, name]);
    setTyped('');
  }

  const chip = (active: boolean) => `inline-flex h-7 items-center gap-1 rounded-md border px-2 font-mono text-xs transition-[background-color,border-color,color,scale] ${ease} active:scale-[0.97]
    ${active ? 'border-accent/70 bg-accent-soft text-accent-text' : 'border-line-strong text-muted hover:border-line-strong hover:bg-panel-2 hover:text-fg'}`;

  return (
    <fieldset className="flex flex-col gap-2">
      <legend className="mb-1.5 text-[13px] font-medium text-muted">{s.tools}</legend>
      {tools.isPending && <p role="status" className="text-xs text-dim">{s.toolsLoading}</p>}
      {tools.isError && <p className="text-xs text-dim">{s.toolsFailed(tools.error.message)}</p>}
      <div className="flex flex-wrap items-center gap-1.5">
        {tools.data?.items.map(tool => (
          <button key={tool.name} type="button" aria-pressed={value.includes(tool.name)} title={tool.description} onClick={() => toggle(tool.name)} className={chip(value.includes(tool.name))}>
            {tool.name}
          </button>
        ))}
        {extra.map(name => (
          <span key={name} className={chip(true)}>
            {name}
            <button type="button" aria-label={s.removeTool(name)} onClick={() => toggle(name)} className="-mr-0.5 rounded text-dim hover:text-fg"><X size={13} aria-hidden /></button>
          </span>
        ))}
        <span className="inline-flex h-7 items-center rounded-md border border-dashed border-line-strong pl-2 pr-0.5 focus-within:border-accent-fg/60">
          <input
            aria-label={s.typeToolLabel} value={typed} onChange={event => setTyped(event.target.value)} placeholder={s.typeToolPlaceholder}
            onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); add(); } }}
            className="w-[200px] border-0 bg-transparent font-mono text-xs text-fg outline-none placeholder:font-sans placeholder:text-dim"
          />
          <button type="button" aria-label={s.addToolLabel} title={s.addToolLabel} onClick={add} className="inline-flex size-6 items-center justify-center rounded text-dim hover:bg-panel-2 hover:text-fg">
            <Plus size={14} aria-hidden />
          </button>
        </span>
      </div>
    </fieldset>
  );
}

/** 编辑 / 预览 for the body; the indicator slides between the two. */
function BodyTabs({ tab, onTab }: { tab: 'edit' | 'preview'; onTab: (tab: 'edit' | 'preview') => void }) {
  const option = (value: 'edit' | 'preview', label: string) => (
    <button
      type="button" role="tab" aria-selected={tab === value} onClick={() => onTab(value)}
      onKeyDown={event => { if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') { event.preventDefault(); onTab(value === 'edit' ? 'preview' : 'edit'); } }}
      tabIndex={tab === value ? 0 : -1}
      className={`relative z-10 h-7 w-16 rounded-md text-[13px] font-medium transition-colors ${ease} ${tab === value ? 'text-fg' : 'text-muted hover:text-fg'}`}
    >
      {label}
    </button>
  );
  return (
    <div role="tablist" aria-label={s.instructions} className="relative inline-flex rounded-lg border border-line-strong bg-bg p-0.5">
      <span
        aria-hidden
        className={`absolute inset-y-0.5 left-0.5 w-16 rounded-md bg-panel-2 transition-[translate] duration-[var(--motion-duration-base,200ms)] ease-[var(--motion-ease-out,cubic-bezier(0.2,0,0,1))] ${tab === 'preview' ? 'translate-x-16' : ''}`}
      />
      {option('edit', s.tabEdit)}
      {option('preview', s.tabPreview)}
    </div>
  );
}

function SkillForm({ skill, categories, formID, onDirty, onSaved, onPending }: {
  skill?: Skill; categories: string[]; formID: string; onDirty: (dirty: boolean) => void; onSaved: (skill: Skill) => void;
  onPending: (state: { pending: boolean; tooLong: boolean; error: string }) => void;
}) {
  const save = useSaveSkill(skill?.id);
  const [name, setName] = useState(skill?.name ?? '');
  const [description, setDescription] = useState(skill?.description ?? '');
  const [category, setCategory] = useState(skill?.category ?? '');
  const [tools, setTools] = useState<string[]>(skill?.tools ?? []);
  const [instructions, setInstructions] = useState(skill?.instructions ?? '');
  const [tab, setTab] = useState<'edit' | 'preview'>('edit');
  const categoryList = useId();
  const panelID = useId();

  const tooLong = lengthOf(name) > limits.name || lengthOf(description) > limits.description || lengthOf(category) > limits.category || lengthOf(instructions) > limits.instructions;
  const error = save.isError ? save.error.message : '';
  // The buttons live in the drawer's footer, outside this form; tell it what they should show.
  useEffect(() => onPending({ pending: save.isPending, tooLong, error }), [save.isPending, tooLong, error, onPending]);
  const touch = <T,>(set: (value: T) => void) => (value: T) => { set(value); onDirty(true); };

  function submit(event: FormEvent) {
    event.preventDefault();
    if (tooLong) return;
    const body: SkillInput = { name: name.trim(), description: description.trim(), category: category.trim(), instructions, tools };
    save.mutate(body, { onSuccess: saved => { onDirty(false); onSaved(saved); } });
  }

  return (
    <form id={formID} onSubmit={submit} className="flex min-h-full flex-col gap-4 px-6 py-5">
      <div className="grid grid-cols-[minmax(0,2fr)_minmax(0,1fr)] gap-x-4 gap-y-4">
        <Field label={s.name} count={lengthOf(name)} max={limits.name}>
          {props => <input {...props} required data-autofocus value={name} onChange={event => touch(setName)(event.target.value)} className={inputClass} />}
        </Field>
        <Field label={s.categoryOptional} count={lengthOf(category)} max={limits.category}>
          {props => (
            <>
              <input {...props} list={categoryList} value={category} onChange={event => touch(setCategory)(event.target.value)} className={inputClass} />
              <datalist id={categoryList}>{categories.map(item => <option key={item} value={item} />)}</datalist>
            </>
          )}
        </Field>
        <div className="col-span-2">
          <Field label={s.description} count={lengthOf(description)} max={limits.description}>
            {props => <input {...props} required value={description} onChange={event => touch(setDescription)(event.target.value)} className={inputClass} />}
          </Field>
        </div>
        <div className="col-span-2"><ToolPicker value={tools} onChange={touch(setTools)} /></div>
      </div>
      <section className="flex min-h-[460px] flex-1 flex-col gap-2">
        <div className="flex items-center gap-3">
          <span className="text-[13px] font-medium text-muted">{s.instructions}</span>
          <span className="text-xs text-dim">{s.markdownHint}</span>
          {lengthOf(instructions) > limits.instructions && <span role="alert" className="text-xs text-bad">{s.counter(lengthOf(instructions), limits.instructions)}</span>}
          <span className="ml-auto"><BodyTabs tab={tab} onTab={setTab} /></span>
        </div>
        <div id={panelID} role="tabpanel" className="flex min-h-0 flex-1 flex-col">
          {tab === 'edit' ? (
            <textarea
              aria-label={s.instructions} required value={instructions} onChange={event => touch(setInstructions)(event.target.value)}
              placeholder={s.instructionsPlaceholder} spellCheck={false}
              className={`min-h-[420px] w-full flex-1 resize-none rounded-lg border border-line-strong bg-bg px-4 py-3 font-mono text-[13px] leading-6 text-fg placeholder:text-dim transition-[border-color] ${ease} focus:border-accent-fg/60 focus:outline-none`}
            />
          ) : (
            <div className="min-h-[420px] flex-1 rounded-lg border border-line bg-bg/40 px-5 py-4">
              {instructions.trim() ? <div className="max-w-[72ch]"><MarkdownView body={instructions} /></div> : <p className="text-[13px] text-dim">{s.previewEmpty}</p>}
            </div>
          )}
        </div>
      </section>
    </form>
  );
}

/** New skill (`id` undefined) or an edit of a custom one, in a wide drawer: the body is long Markdown. */
export function SkillEditor({ id, open, categories, onClose, onSaved }: {
  id?: string; open: boolean; categories: string[]; onClose: () => void; onSaved: (skill: Skill) => void;
}) {
  const canOperate = useCanOperate();
  const existing = useSkill(id);
  const formID = useId();
  const [dirty, setDirty] = useState(false);
  const [asking, setAsking] = useState(false);
  const [state, setState] = useState({ pending: false, tooLong: false, error: '' });

  const close = () => (dirty ? setAsking(true) : onClose());
  const ready = canOperate && (id === undefined || (existing.data && !existing.data.builtin));
  let notice: ReactNode = null;
  if (!canOperate) notice = <EmptyState title={s.noPermissionTitle}>{s.noPermissionBody}</EmptyState>;
  else if (id !== undefined && existing.isPending) notice = null;
  else if (id !== undefined && existing.isError) notice = <EmptyState tone="bad" title={s.loadFailed} action={<Button size="sm" onClick={() => void existing.refetch()}>{s.retry}</Button>}>{existing.error.message}</EmptyState>;
  else if (existing.data?.builtin) notice = <EmptyState title={s.builtinLockedTitle}>{s.builtinLockedBody}</EmptyState>;

  return (
    <Drawer
      open={open} onClose={close} closeLabel={s.close} width="w-[min(960px,100vw)]"
      title={id === undefined ? s.newTitle : existing.data ? s.editTitle(existing.data.name) : ' '}
      footer={ready && (
        <>
          {state.error && <p role="alert" className="min-w-0 truncate text-[13px] text-bad">{state.error}</p>}
          {!state.error && state.tooLong && <p role="alert" className="min-w-0 truncate text-[13px] text-bad">{s.tooLong}</p>}
          <div className="ml-auto flex gap-2">
            <Button onClick={close}>{s.cancel}</Button>
            <Button type="submit" form={formID} variant="primary" aria-label={s.saveLabel} disabled={state.pending || state.tooLong} className="active:scale-[0.97]">
              {state.pending ? s.saving : s.save}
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
      <Confirm
        open={asking} danger title={s.discardTitle} text={s.discardText} confirmLabel={s.discard}
        onClose={() => setAsking(false)} onConfirm={() => { setAsking(false); setDirty(false); onClose(); }}
      />
    </Drawer>
  );
}
