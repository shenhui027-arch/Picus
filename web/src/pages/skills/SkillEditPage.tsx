import { useId, useState, type FormEvent, type ReactNode } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { Button, EmptyState, Page, PageHeader, Panel } from '../../ui';
import { useAssistantTools } from '../assistant/api';
import { MarkdownView } from '../knowledge/MarkdownView';
import { lengthOf, limits, useSaveSkill, useSkill, useSkills, type Skill, type SkillInput } from './api';
import { inputClass, useCanOperate } from './parts';
import { strings as s } from './strings';

function Field({ label, count, max, hint, children }: { label: string; count?: number; max?: number; hint?: string; children: (props: { id: string; 'aria-describedby'?: string }) => ReactNode }) {
  const id = useId();
  const over = count !== undefined && max !== undefined && count > max;
  return (
    <div className="flex flex-col gap-1">
      <div className="flex items-baseline gap-2">
        <label htmlFor={id} className="text-[13px] font-medium">{label}</label>
        {count !== undefined && max !== undefined && <span className={`ml-auto text-xs ${over ? 'text-bad' : 'text-dim'}`}>{s.counter(count, max, over)}</span>}
      </div>
      {children({ id, 'aria-describedby': hint ? `${id}-hint` : undefined })}
      {hint && <p id={`${id}-hint`} className="text-xs text-dim">{hint}</p>}
    </div>
  );
}

/** Picks tool names from the platform's tools, and accepts typed ones the list does not have. */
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

  return (
    <fieldset className="flex flex-col gap-2">
      <legend className="mb-1 text-[13px] font-medium">{s.tools}</legend>
      <p className="text-xs text-dim">{s.toolsHint}</p>
      {tools.isPending && <p role="status" className="text-xs text-muted">{s.toolsLoading}</p>}
      {tools.isError && <p className="text-xs text-muted">{s.toolsFailed(tools.error.message)}</p>}
      {tools.data && (
        <div className="flex flex-wrap gap-x-4 gap-y-1.5">
          {tools.data.items.map(tool => (
            <label key={tool.name} title={tool.description} className="inline-flex items-center gap-1.5 font-mono text-xs">
              <input type="checkbox" checked={value.includes(tool.name)} onChange={() => toggle(tool.name)} className="accent-accent" />{tool.name}
            </label>
          ))}
        </div>
      )}
      {extra.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {extra.map(name => (
            <span key={name} className="inline-flex items-center gap-1 rounded bg-panel-2 px-1.5 font-mono text-[11px] leading-5 text-code-fg">
              {name}
              <button type="button" aria-label={s.removeTool(name)} onClick={() => toggle(name)} className="text-dim hover:text-fg">×</button>
            </span>
          ))}
        </div>
      )}
      <div className="flex gap-2">
        <input
          aria-label={s.typeToolLabel} value={typed} onChange={event => setTyped(event.target.value)} placeholder={s.typeToolPlaceholder}
          onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); add(); } }}
          className={`${inputClass} max-w-xs font-mono text-xs`}
        />
        <Button size="sm" aria-label={s.addToolLabel} className="h-8" onClick={add}>{s.addTool}</Button>
      </div>
    </fieldset>
  );
}

function SkillForm({ skill, categories }: { skill?: Skill; categories: string[] }) {
  const navigate = useNavigate();
  const save = useSaveSkill(skill?.id);
  const [name, setName] = useState(skill?.name ?? '');
  const [description, setDescription] = useState(skill?.description ?? '');
  const [category, setCategory] = useState(skill?.category ?? '');
  const [tools, setTools] = useState<string[]>(skill?.tools ?? []);
  const [instructions, setInstructions] = useState(skill?.instructions ?? '');
  const categoryList = useId();

  const tooLong = lengthOf(name) > limits.name || lengthOf(description) > limits.description || lengthOf(category) > limits.category || lengthOf(instructions) > limits.instructions;
  const cancelTo = skill ? `/skills/${skill.id}` : '/skills';

  function submit(event: FormEvent) {
    event.preventDefault();
    const body: SkillInput = { name: name.trim(), description: description.trim(), category: category.trim(), instructions, tools };
    save.mutate(body, { onSuccess: saved => void navigate(`/skills/${saved.id}`, { replace: true }) });
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-4">
      <Panel>
        <div className="grid gap-x-4 gap-y-3 px-4 py-3.5 sm:grid-cols-2">
          <Field label={s.name} count={lengthOf(name)} max={limits.name} hint={s.nameHint}>
            {props => <input {...props} required value={name} onChange={event => setName(event.target.value)} className={inputClass} />}
          </Field>
          <Field label={s.categoryOptional} count={lengthOf(category)} max={limits.category} hint={s.categoryHint}>
            {props => (
              <>
                <input {...props} list={categoryList} value={category} onChange={event => setCategory(event.target.value)} className={inputClass} />
                <datalist id={categoryList}>{categories.map(item => <option key={item} value={item} />)}</datalist>
              </>
            )}
          </Field>
          <div className="sm:col-span-2">
            <Field label={s.description} count={lengthOf(description)} max={limits.description} hint={s.descriptionHint}>
              {props => <input {...props} required value={description} onChange={event => setDescription(event.target.value)} className={inputClass} />}
            </Field>
          </div>
          <div className="sm:col-span-2"><ToolPicker value={tools} onChange={setTools} /></div>
        </div>
      </Panel>
      <div className="grid gap-4 lg:grid-cols-2">
        <Panel className="p-4">
          <Field label={s.instructions} count={lengthOf(instructions)} max={limits.instructions}>
            {props => (
              <textarea
                {...props} required value={instructions} onChange={event => setInstructions(event.target.value)} placeholder={s.instructionsPlaceholder} spellCheck={false}
                className="min-h-[420px] w-full resize-y rounded-lg border border-line-strong bg-bg p-2.5 font-mono text-xs leading-5 text-fg placeholder:text-dim"
              />
            )}
          </Field>
        </Panel>
        <Panel title={s.preview} className="min-w-0">
          <div className="px-4 py-3">
            {instructions.trim() ? <MarkdownView body={instructions} /> : <p className="text-[13px] text-muted">{s.previewEmpty}</p>}
          </div>
        </Panel>
      </div>
      {save.isError && <p role="alert" className="text-[13px] text-bad">{save.error.message}</p>}
      {tooLong && <p role="alert" className="text-[13px] text-bad">{s.tooLong}</p>}
      <div className="flex gap-2">
        <Button type="submit" variant="primary" aria-label={s.saveLabel} disabled={save.isPending || tooLong}>{save.isPending ? s.saving : s.save}</Button>
        <Button aria-label={s.cancel} onClick={() => void navigate(cancelTo)}>{s.cancel}</Button>
      </div>
    </form>
  );
}

/** `/skills/new` and `/skills/:id/edit`: a full-width editor, since the body is long. */
export function SkillEditPage() {
  const { id } = useParams();
  const canOperate = useCanOperate();
  const existing = useSkill(id);
  const list = useSkills();
  const categories = [...new Set((list.data?.items ?? []).map(item => item.category).filter(Boolean))].sort();
  const back = <Link to={id ? `/skills/${id}` : '/skills'} aria-label={s.backLabel} className="text-[13px] text-accent-fg hover:underline">{s.back}</Link>;
  const notice = (node: ReactNode) => <Page>{back}<div className="rounded-[10px] border border-line bg-panel">{node}</div></Page>;

  if (!canOperate) return notice(<EmptyState title={s.noPermissionTitle}>{s.noPermissionBody}</EmptyState>);
  if (id !== undefined && existing.isPending) return <Page>{back}<EmptyState title={s.loadingOne} /></Page>;
  if (id !== undefined && existing.isError) {
    return notice(<EmptyState tone="bad" title={s.loadFailed} action={<Button onClick={() => void existing.refetch()}>{s.retry}</Button>}>{existing.error.message}</EmptyState>);
  }
  if (existing.data?.builtin) return notice(<EmptyState title={s.builtinLockedTitle}>{s.builtinLockedBody}</EmptyState>);

  return (
    <Page>
      {back}
      <PageHeader title={existing.data ? s.editTitle(existing.data.name) : s.newTitle} description={s.howItWorks} />
      <SkillForm key={existing.data?.id ?? 'new'} skill={existing.data} categories={categories} />
    </Page>
  );
}
