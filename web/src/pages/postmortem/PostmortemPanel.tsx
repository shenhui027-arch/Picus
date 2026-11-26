import { BookOpen, FileText, Sparkles } from 'lucide-react';
import { useRef, useState, type ReactElement } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatDateTime } from '../../lib/format';
import { useLeaveGuard } from '../../lib/leave';
import { useMe } from '../../lib/session';
import { Badge, Button, ConfirmDialog, EmptyState, Panel, Spinner, TagInput, Tooltip } from '../../ui';
import { useTimezone } from '../incidents/time';
import {
  editableOf, useCreatePostmortem, usePostmortemStep, usePostmortemView, useReloadPostmortem, useSavePostmortem,
  type AiField, type Editable, type Postmortem, type PostmortemView,
} from './api';
import { ActionItemsEditor, AiMark, Disposal, ImpactFacts, LongText, PostmortemBadge, ReadText, Section, TimelineEditor, type Keyed } from './parts';

/** A disabled button shows no tooltip of its own, so the reason hangs on a focusable wrapper. */
function WithReason({ reason, children }: { reason: string | null; children: ReactElement }) {
  if (!reason) return children;
  return <Tooltip content={reason}><span tabIndex={0} className="inline-flex [&>button]:pointer-events-none">{children}</span></Tooltip>;
}

let lastKey = 0;
const newKey = () => ++lastKey;

/** The form keeps a key on every list row so rows can animate in and out; the server never sees it. */
interface Form extends Omit<Editable, 'timeline' | 'action_items'> {
  timeline: Keyed<Editable['timeline'][number]>[];
  action_items: Keyed<Editable['action_items'][number]>[];
}

const byTime = (a: { at: string }, b: { at: string }) => new Date(a.at).getTime() - new Date(b.at).getTime();

function toForm(postmortem: Postmortem): Form {
  const editable = editableOf(postmortem);
  return {
    ...editable,
    timeline: editable.timeline.map(item => ({ ...item, key: newKey() })),
    action_items: editable.action_items.map(item => ({ ...item, key: newKey() })),
  };
}

/** What a save sends: rows without their keys, the timeline in order, follow-ups with no text left out. */
function toEditable(form: Form | Editable): Editable {
  return {
    summary: form.summary,
    services: form.services,
    timeline: [...form.timeline]
      .sort(byTime)
      .map(({ at, text, actor, phase, source, truncated, omitted }) => ({
        at,
        text,
        actor,
        ...(phase ? { phase } : {}),
        ...(source ? { source } : {}),
        truncated,
        omitted,
      })),
    root_cause: form.root_cause,
    lessons: form.lessons,
    action_items: form.action_items
      .filter(
        item =>
          item.text.trim() ||
          item.owner.trim() ||
          Boolean(item.type) ||
          Boolean(item.due?.trim()),
      )
      .map(({ text, type, owner, due, status }) => ({
        text: text.trim(),
        ...(type ? { type } : {}),
        owner: owner.trim(),
        ...(due?.trim() ? { due: due.trim() } : {}),
        status,
      })),
    ai_fields: [...form.ai_fields].sort(),
  };
}

const sameAs = (form: Form, postmortem: Postmortem) => JSON.stringify(toEditable(form)) === JSON.stringify(toEditable(editableOf(postmortem)));

/** The longest root cause a postmortem keeps, in characters, as the server counts them. */
const rootCauseMax = 4000;
const aiFieldNames: AiField[] = ['summary', 'root_cause', 'lessons'];

function PostmortemEditor({ view, incidentId }: { view: PostmortemView; incidentId: number }) {
  const { t } = useTranslation('postmortem');
  const role = useMe().data?.role;
  const canEdit = role === 'admin' || role === 'operator';
  const timezone = useTimezone();
  const postmortem = view.postmortem as Postmortem;
  const confirmed = postmortem.status === 'confirmed';

  const [form, setForm] = useState(() => toForm(postmortem));
  const [syncedVersion, setSyncedVersion] = useState(postmortem.version);
  // Each AI-filled field gets a new revision, so its new text eases in rather than snapping.
  const [revisions, setRevisions] = useState<Record<AiField, number>>({ summary: 0, root_cause: 0, lessons: 0 });
  const fresh = useRef(new Set<number>()).current;
  const dirty = !sameAs(form, postmortem);

  // A change made elsewhere (another tab, another person) is taken in while there is nothing unsaved here.
  if (postmortem.version !== syncedVersion) {
    setSyncedVersion(postmortem.version);
    if (!dirty) setForm(toForm(postmortem));
  }

  const save = useSavePostmortem(incidentId);
  const confirm = usePostmortemStep(incidentId, 'confirm');
  const draft = usePostmortemStep(incidentId, 'draft');
  const saveCase = usePostmortemStep(incidentId, 'case');
  const busy = save.isPending || confirm.isPending || draft.isPending || saveCase.isPending;
  const failed = [save, confirm, draft, saveCase].find(mutation => mutation.isError)?.error ?? null;
  const conflict = failed instanceof ApiError && failed.code === 'postmortem.conflict';
  const reopened = !view.eligible;
  const reloadView = useReloadPostmortem(incidentId);
  const [reloading, setReloading] = useState(false);

  const [asking, setAsking] = useState<'draft' | 'confirm' | 'import' | null>(null);
  const leave = useLeaveGuard(dirty && canEdit);

  const adopt = (next: PostmortemView) => {
    if (!next.postmortem) return;
    setSyncedVersion(next.postmortem.version);
    setForm(toForm(next.postmortem));
  };
  const reset = () => [save, confirm, draft, saveCase].forEach(mutation => mutation.reset());
  /** Takes the server's copy over the form; what was typed and not saved is dropped. */
  const reload = async () => {
    setReloading(true);
    try {
      adopt(await reloadView());
      reset();
    } catch {
      // The conflict note stays; the button can be pressed again.
    } finally {
      setReloading(false);
    }
  };

  /** Saves pending edits first, so a step never acts on an older version than the one on screen. */
  const flush = async (): Promise<number | null> => {
    if (!dirty) return postmortem.version;
    try {
      const saved = await save.mutateAsync({ id: postmortem.id, body: { ...toEditable(form), version: postmortem.version } });
      adopt(saved);
      return saved.postmortem?.version ?? null;
    } catch {
      return null;
    }
  };
  const runStep = async (step: typeof confirm, after?: (view: PostmortemView) => void) => {
    reset();
    const version = await flush();
    if (version === null) return;
    step.mutate({ id: postmortem.id, version }, { onSuccess: next => { adopt(next); after?.(next); } });
  };

  const setText = (field: AiField, value: string) =>
    setForm(current => ({ ...current, [field]: value, ai_fields: current.ai_fields.filter(name => name !== field) }));
  const bump = (fields: AiField[]) => setRevisions(current => ({ ...current, ...Object.fromEntries(fields.map(field => [field, current[field] + 1])) }));

  const startDraft = () => {
    setAsking(null);
    void runStep(draft, next => bump(next.postmortem?.ai_fields ?? []));
  };
  const importConclusion = () => {
    setAsking(null);
    if (!view.investigation) return;
    setForm(current => ({ ...current, root_cause: conclusion, ai_fields: [...new Set<AiField>([...current.ai_fields, 'root_cause'])] }));
    bump(['root_cause']);
  };

  const aiOn = (field: AiField) => !confirmed && form.ai_fields.includes(field);
  const hasText = aiFieldNames.some(field => form[field].trim() !== '');
  const blankLine = form.timeline.some(item => !item.omitted && !item.text.trim());
  const blankItem = form.action_items.some(
    item =>
      !item.text.trim() &&
      (item.owner.trim() !== '' || Boolean(item.type) || Boolean(item.due?.trim())),
  );
  const rootCauseMissing = !form.root_cause.trim();
  const saveReason = blankLine ? t('reason.blankLine') : blankItem ? t('reason.blankItem') : confirmed && rootCauseMissing ? t('reason.rootCause') : null;
  const confirmReason = reopened ? t('reason.reopened') : rootCauseMissing ? t('reason.rootCause') : saveReason;
  const draftReason = reopened ? t('reason.reopened') : !view.ai.model_configured ? t('reason.noModel') : saveReason;
  const investigation = view.investigation;
  // A report that found no fault is carried over as that finding, cut to what the field holds.
  const conclusion = Array.from(investigation?.root_cause || (investigation?.no_fault ? t('noFaultConclusion', { reason: investigation.no_fault }) : '')).slice(0, rootCauseMax).join('');
  const canImport = canEdit && !confirmed && !!conclusion && conclusion !== form.root_cause;
  const investigationState = investigation?.status === 'confirmed' ? 'confirmed' : 'unconfirmed';
  const casePending = reopened ? t('reason.reopened') : saveReason;

  const textField = (field: AiField, label: string, max: number, extra?: ReactElement | false) => (
    <Section title={label} extra={<>{aiOn(field) && <AiMark />}{extra}</>}>
      <div key={revisions[field]} className={revisions[field] ? 'ui-swap' : undefined}>
        {canEdit ? <LongText label={label} value={form[field]} maxLength={max} onChange={value => setText(field, value)} /> : <ReadText text={form[field]} />}
      </div>
    </Section>
  );

  // One solid button: Save while there are edits, otherwise Confirm on a draft.
  const primary = dirty ? 'save' : confirmed ? null : 'confirm';

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <PostmortemBadge status={postmortem.status} />
        {confirmed && postmortem.confirmed_at ? (
          <span className="text-[13px] text-muted">
            <Trans t={t} i18nKey="confirmedBy" values={{ name: postmortem.confirmed_by_name || t('someone'), when: formatDateTime(postmortem.confirmed_at, timezone, { dateStyle: 'medium', timeStyle: 'short' }) }} components={{ name: <span className="text-fg" /> }} />
          </span>
        ) : (
          <span className="text-[13px] text-muted">{t('updatedBy', { name: postmortem.updated_by_name || postmortem.created_by_name || t('someone'), when: formatDateTime(postmortem.updated_at, timezone, { dateStyle: 'medium', timeStyle: 'short' }) })}</span>
        )}
        {reopened && <span className="ui-reveal"><Badge tone="warn">{t('reopened')}</Badge></span>}
        {dirty && canEdit && <span className="ui-reveal inline-flex items-center gap-1.5 text-xs text-warn"><span aria-hidden className="size-1.5 rounded-full bg-warn" />{t('unsaved')}</span>}
        {view.case && (
          <span className="ui-reveal inline-flex items-center gap-2 text-[13px]">
            <Link to={`/knowledge/documents/${view.case.document_id}`} className="motion-fast inline-flex items-center gap-1.5 font-medium text-accent-fg transition-colors hover:underline">
              <BookOpen size={14} aria-hidden />{t('case.link')}
            </Link>
            {view.case.stale && <Badge tone="warn">{t('case.stale')}</Badge>}
          </span>
        )}
        {view.page ? (
          <span className="ui-reveal inline-flex items-center gap-1.5 text-[13px]">
            <Link to={`/reports/${view.page.page_id}`} className="motion-fast inline-flex items-center gap-1.5 font-medium text-accent-fg transition-colors hover:underline">
              <FileText size={14} aria-hidden />{t('page.open')}
            </Link>
            <span className="text-xs tabular-nums text-dim">{t('page.version', { version: view.page.version })}</span>
          </span>
        ) : (
          <span className="text-xs text-dim">{t('page.unpublished')}</span>
        )}
        {canEdit && (
          <div className="ml-auto flex flex-wrap items-center gap-2">
            {!confirmed && (
              <WithReason reason={draftReason}>
                <Button disabled={busy || conflict || !!draftReason} onClick={() => (hasText ? setAsking('draft') : startDraft())}>
                  {draft.isPending ? <Spinner /> : <Sparkles size={14} aria-hidden />}
                  {draft.isPending ? t('draft.running') : t('draft.button')}
                </Button>
              </WithReason>
            )}
            {confirmed && (!view.case || view.case.stale) && (
              <WithReason reason={casePending}>
                <Button disabled={busy || conflict || !!casePending} onClick={() => void runStep(saveCase)}>
                  {saveCase.isPending ? <Spinner /> : <BookOpen size={14} aria-hidden />}
                  {view.case ? t('case.update') : t('case.save')}
                </Button>
              </WithReason>
            )}
            {!confirmed && (
              <WithReason reason={confirmReason}>
                <Button variant={primary === 'confirm' ? 'primary' : 'secondary'} disabled={busy || conflict || !!confirmReason} onClick={() => (form.ai_fields.length > 0 ? setAsking('confirm') : void runStep(confirm))}>
                  {confirm.isPending && <Spinner />}{t('confirm.button')}
                </Button>
              </WithReason>
            )}
            {dirty && (
              <WithReason reason={saveReason}>
                <Button
                  variant="primary" className="ui-reveal" disabled={busy || conflict || !!saveReason}
                  onClick={() => { reset(); save.mutate({ id: postmortem.id, body: { ...toEditable(form), version: postmortem.version } }, { onSuccess: adopt }); }}
                >
                  {save.isPending && <Spinner />}{t('save')}
                </Button>
              </WithReason>
            )}
          </div>
        )}
        {conflict && (
          <p role="alert" className="ui-reveal m-0 flex basis-full flex-wrap items-center gap-x-3 gap-y-1.5 text-[13px] text-warn">
            {t('conflict.text')}
            <Button size="sm" disabled={reloading} onClick={() => void reload()}>{reloading && <Spinner />}{t('conflict.reload')}</Button>
          </p>
        )}
        {failed && !conflict && <p role="alert" className="ui-reveal m-0 basis-full text-[13px] text-bad">{failed.message}</p>}
      </div>

      <div className="flex flex-wrap items-start gap-4">
        <div inert={draft.isPending} className={`min-w-0 flex-[999_1_560px] motion-base transition-opacity ${draft.isPending ? 'opacity-60' : ''}`}>
          <Panel>
            {textField('summary', t('fields.summary'), 2000)}
            <Section title={t('fields.timeline')}>
              <TimelineEditor
                items={form.timeline} editable={canEdit} timezone={timezone} fresh={fresh} newKey={newKey}
                onChange={update => setForm(current => ({ ...current, timeline: update(current.timeline) }))}
              />
            </Section>
            {textField('root_cause', t('fields.rootCause'), rootCauseMax, canImport && (
              <Button
                variant="ghost" size="sm" className="ml-auto" disabled={busy || conflict}
                onClick={() => (form.root_cause.trim() ? setAsking('import') : importConclusion())}
              >
                <Sparkles size={13} aria-hidden />{t('import.button', { state: t(`import.${investigationState}`) })}
              </Button>
            ))}
            <Section title={t('fields.actionItems')}>
              <ActionItemsEditor
                items={form.action_items} editable={canEdit} timezone={timezone} fresh={fresh} newKey={newKey}
                onChange={update => setForm(current => ({ ...current, action_items: update(current.action_items) }))}
              />
            </Section>
            {textField('lessons', t('fields.lessons'), 4000)}
          </Panel>
        </div>

        <div className="flex min-w-0 flex-[1_1_300px] flex-col gap-4">
          <Panel title={t('fields.impact')}>
            <div className="flex flex-col gap-3 px-4 py-3">
              {canEdit ? (
                <TagInput
                  aria-label={t('impact.services')} placeholder={t('impact.addService')} value={form.services} max={30} mono
                  accept={word => word.length <= 100} onChange={services => setForm(current => ({ ...current, services }))}
                />
              ) : form.services.length > 0 ? (
                <div className="flex flex-wrap gap-1">{form.services.map(name => <span key={name} className="rounded-md bg-panel-2 px-2 font-mono text-xs leading-6">{name}</span>)}</div>
              ) : (
                <p className="m-0 text-[13px] text-dim">{t('impact.noServices')}</p>
              )}
              <ImpactFacts impact={view.impact} durations={view.durations} timezone={timezone} />
            </div>
          </Panel>
          <Panel title={t('fields.disposal')}>
            <div className="px-4 py-2.5"><Disposal disposal={view.disposal} timezone={timezone} /></div>
          </Panel>
        </div>
      </div>

      <ConfirmDialog
        open={asking === 'draft'} onOpenChange={open => { if (!open) setAsking(null); }} tone="primary"
        title={t('draft.overwriteTitle')} confirm={t('draft.overwrite')} onConfirm={startDraft}
      >
        {t('draft.overwriteText')}
      </ConfirmDialog>
      <ConfirmDialog
        open={asking === 'import'} onOpenChange={open => { if (!open) setAsking(null); }} tone="primary"
        title={t('import.replaceTitle')} confirm={t('import.replace')} onConfirm={importConclusion}
      >
        {t('import.replaceText', { source: t(investigationState === 'confirmed' ? 'import.sourceConfirmed' : 'import.sourceUnconfirmed') })}
      </ConfirmDialog>
      <ConfirmDialog
        open={asking === 'confirm'} onOpenChange={open => { if (!open) setAsking(null); }} tone="primary"
        title={t('confirm.aiTitle')} confirm={t('confirm.button')} onConfirm={() => { setAsking(null); void runStep(confirm); }}
      >
        {t('confirm.aiText')}
      </ConfirmDialog>
      <ConfirmDialog
        open={leave.held} onOpenChange={open => { if (!open) leave.stay(); }} title={t('discard.title')} confirm={t('discard.confirm')}
        onConfirm={leave.leave}
      >
        {t('discard.text')}
      </ConfirmDialog>
    </div>
  );
}

/** The incident's postmortem: started from here once the incident is over, then written, confirmed and kept as a case. */
export function PostmortemPanel({ incidentId }: { incidentId: number }) {
  const { t } = useTranslation('postmortem');
  const role = useMe().data?.role;
  const canEdit = role === 'admin' || role === 'operator';
  const view = usePostmortemView(incidentId);
  const create = useCreatePostmortem(incidentId);

  if (view.isPending) {
    return (
      <div role="status" aria-label={t('loading')} className="flex flex-wrap items-start gap-4">
        <div className="flex min-w-0 flex-[999_1_560px] flex-col gap-3 rounded-[10px] border border-line bg-panel px-5 py-4">
          <div className="ui-skeleton h-4 w-24 rounded" />
          <div className="ui-skeleton h-16 rounded-lg" />
          <div className="ui-skeleton h-4 w-24 rounded" />
          <div className="ui-skeleton h-24 rounded-lg" />
        </div>
        <div className="ui-skeleton h-40 min-w-0 flex-[1_1_300px] rounded-[10px]" />
      </div>
    );
  }
  if (view.isError) {
    return <Panel><EmptyState tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void view.refetch()}>{t('retry')}</Button>}>{view.error.message}</EmptyState></Panel>;
  }
  if (!view.data.postmortem) {
    return (
      <Panel className="page-enter">
        <EmptyState
          title={view.data.eligible ? t('empty.title') : t('empty.notOver')}
          action={view.data.eligible && canEdit ? (
            <Button variant="primary" disabled={create.isPending} onClick={() => create.mutate()}>{create.isPending && <Spinner />}{t('empty.start')}</Button>
          ) : undefined}
        >
          {create.isError ? <span role="alert" className="text-bad">{create.error.message}</span> : undefined}
        </EmptyState>
      </Panel>
    );
  }
  return <div className="page-enter"><PostmortemEditor key={view.data.postmortem.id} view={view.data} incidentId={incidentId} /></div>;
}
