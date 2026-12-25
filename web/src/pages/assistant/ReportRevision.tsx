import { lazy, Suspense, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import type { ReportSelectionRef } from '../../genui/selection';
import { api, ApiError } from '../../lib/api';
import { formatClock } from '../../lib/format';
import { useMe } from '../../lib/session';
import { Button, Dialog, DialogContent, DialogFooter, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import { usePageDetail } from '../reports/api';
import type { BlockWidth, ChartBlockData, ResolvedBlock, TableBlockData, VersionDiff } from '../reports/types';
import { editScopes, parseReportProposal, revisionTitleLimit, type EditScope, type ProposalEdit } from './reportProposal';

export { stripReportProposal } from './reportProposal';

type RevisionBlock = ResolvedBlock & { hidden?: boolean; section?: string };

const DiffCard = lazy(() => import('../reports/BlockDiffCard').then(module => ({ default: module.BlockDiffCard })));
const widths: BlockWidth[] = ['full', 'two-thirds', 'half', 'one-third'];
const kinds: NonNullable<ProposalEdit['kind']>[][] = [['line', 'area'], ['pie', 'donut'], ['gauge', 'progress']];
const inputStyle = 'w-full min-w-0 rounded-md border border-line bg-bg px-2.5 py-2 text-sm leading-5 text-fg focus-visible:border-accent';

function choiceLabel<T extends string>(choices: readonly T[], value: string) {
  return choices.find(item => item === value);
}

function chartKinds(chart: ChartBlockData) {
  if ((chart.axis_units?.length ?? 0) > 1) return;
  return kinds.find(group => group.some(kind => kind === (chart.kind ?? 'line')));
}

// Only offer a batch the editor can represent against this exact snapshot.
function matchesBlock(edit: ProposalEdit, block?: ResolvedBlock) {
  if (!block) return false;
  if (!edit.kind && !edit.series && !edit.window && !edit.sort) return true;
  if (block.state !== 'ok' || !block.data) return false;
  if (edit.sort) {
    const table = block.data as TableBlockData;
    return block.type === 'table' && !edit.kind && !edit.series && !edit.window && !table.figure &&
      !!table.rows?.length && table.columns?.some(column => column.key === edit.sort?.field);
  }
  if (block.type !== 'chart') return false;
  const chart = block.data as ChartBlockData;
  if (edit.kind && !chartKinds(chart)?.includes(edit.kind)) return false;
  if ((edit.series || edit.window) && !['line', 'area'].includes(chart.kind ?? 'line')) return false;
  if (edit.series && ((chart.axis_units?.length ?? 0) > 1 || edit.series.some(i => !chart.series?.[i]))) return false;
  return !edit.window || chart.time_x !== false;
}

function RevisionInput({ block, edit, change, id, version, language, timezone }: {
  block: RevisionBlock;
  edit: ProposalEdit;
  change: (value: ProposalEdit) => void;
  id: number;
  version: number;
  language: string;
  timezone?: string;
}) {
  const { t } = useTranslation('assistant');
  const chart = block.type === 'chart' ? block.data as ChartBlockData | undefined : undefined;
  const table = block.type === 'table' ? block.data as TableBlockData | undefined : undefined;
  const family = chart && block.state === 'ok' ? chartKinds(chart) : undefined;
  const currentKind = chart && family ? choiceLabel(family, chart.kind ?? 'line') : undefined;
  const title = block.title ?? block.key;
  const limit = revisionTitleLimit(block.type, language);
  const length = [...(edit.title?.trim() ?? '')].length;
  const currentHidden = edit.hidden ?? Boolean(block.hidden);
  const sectionValue = edit.section ?? block.section ?? '';
  const showSectionField = edit.section !== undefined || Boolean(block.section);
  const showHiddenToggle = edit.hidden !== undefined || Boolean(block.hidden);
  return <section className="grid min-w-0 gap-3 border-b border-line py-4 first:pt-0 last:border-0 last:pb-0">
    <div className="flex flex-wrap items-center gap-2">
      <a className="text-sm font-semibold text-accent-fg hover:underline"
        href={'/reports/' + id + '/v/' + version + '?block=' + encodeURIComponent(block.key)}>{title}</a>
      <span className="text-xs text-dim">{block.refs?.join(' · ')}</span>
    </div>
    {block.takeaway && <p className="m-0 text-[13px] leading-5 text-muted">{block.takeaway}</p>}
    <div className="flex flex-wrap items-end gap-2.5">
      <label className="grid min-w-0 grow basis-48 gap-1">
        <span className="flex justify-between gap-2">{t('revision.title')}
          <span className={length > limit ? 'text-bad' : 'text-dim'}>{length} / {limit}</span>
        </span>
        <input aria-label={t('revision.title')} aria-invalid={length > limit} className={inputStyle} placeholder={title}
          value={edit.title ?? ''} onChange={e => change({ ...edit, title: e.target.value || undefined })} />
      </label>
      <div className="grid min-w-0 gap-1">{t('revision.width')}
        <Select value={edit.width ?? block.width} onValueChange={value => change({ ...edit, width: value === block.width ? undefined : choiceLabel(widths, value) })}>
          <SelectTrigger aria-label={t('revision.width')}><SelectValue /></SelectTrigger>
          <SelectContent>{widths.map(item => <SelectItem key={item} value={item}>{t('revision.widths.' + item)}</SelectItem>)}</SelectContent>
        </Select>
      </div>
      {family && currentKind && <div className="grid min-w-0 gap-1">{t('revision.kind')}
        <Select value={edit.kind ?? currentKind} onValueChange={value => change({ ...edit, kind: value === currentKind ? undefined : choiceLabel(family, value) })}>
          <SelectTrigger aria-label={t('revision.kind')}><SelectValue /></SelectTrigger>
          <SelectContent>{family.map(item => <SelectItem key={item} value={item}>{t('revision.kinds.' + item)}</SelectItem>)}</SelectContent>
        </Select>
      </div>}
    </div>
    {table?.columns?.length && table.rows?.length && !table.figure && block.state === 'ok' ? <div className="flex flex-wrap items-center gap-2">
      <Select value={edit.sort?.field ?? ''} onValueChange={field => change({ ...edit, sort: {field, desc: edit.sort?.desc ?? true} })}>
        <SelectTrigger aria-label={t('revision.sort')} className="max-w-full"><SelectValue placeholder={t('revision.sort')} /></SelectTrigger>
        <SelectContent>{table.columns.filter(column => column.key).map(column =>
          <SelectItem key={column.key} value={column.key}>{column.label || column.key}</SelectItem>)}</SelectContent>
      </Select>
      {edit.sort && <>
        <Button variant="secondary" size="sm" onClick={() => change({ ...edit, sort: { field: edit.sort!.field, desc: !edit.sort!.desc } })}>
          {t(edit.sort.desc ? 'revision.desc' : 'revision.asc')}</Button>
        <Button variant="ghost" size="sm" onClick={() => change({ ...edit, sort: undefined })}>{t('revision.clearSort')}</Button>
      </>}
    </div> : null}
    {edit.window && <div className="flex flex-wrap items-center gap-2">
      <span>{t('revision.window')} · {formatClock(edit.window.from_ms, timezone, true)} – {formatClock(edit.window.to_ms, timezone, true)} {timezone}</span>
      <Button variant="ghost" size="sm" onClick={() => change({ ...edit, window: undefined })}>{t('revision.restore')}</Button>
    </div>}
    {edit.series && <div className="flex flex-wrap items-center gap-2">
      <span>{t('revision.series')} · {edit.series.map(i => chart?.series?.[i]?.label || '#' + (i + 1)).join(' · ')}</span>
      <Button variant="ghost" size="sm" onClick={() => change({ ...edit, series: undefined })}>{t('revision.restore')}</Button>
    </div>}
    {edit.before && <div className="flex flex-wrap items-center gap-2">
      <span>{t('revision.move', { key: edit.before })}</span>
      <Button variant="ghost" size="sm" onClick={() => change({ ...edit, before: undefined })}>{t('revision.restore')}</Button>
    </div>}
    {edit.after && <div className="flex flex-wrap items-center gap-2">
      <span>{t('revision.moveAfter', { key: edit.after })}</span>
      <Button variant="ghost" size="sm" onClick={() => change({ ...edit, after: undefined })}>{t('revision.restore')}</Button>
    </div>}
    {showHiddenToggle && <div className="flex flex-wrap items-center gap-2">
      <span>{t(currentHidden ? 'revision.hidden' : 'revision.visible')}</span>
      <Button
        variant="secondary"
        size="sm"
        onClick={() => {
          const next = !currentHidden;
          change({ ...edit, hidden: next === Boolean(block.hidden) ? undefined : next });
        }}
      >
        {t(currentHidden ? 'revision.showBlock' : 'revision.hideBlock')}
      </Button>
      {edit.hidden !== undefined && (
        <Button variant="ghost" size="sm" onClick={() => change({ ...edit, hidden: undefined })}>{t('revision.restore')}</Button>
      )}
    </div>}
    {showSectionField && <label className="grid min-w-0 gap-1">
      <span className="flex justify-between gap-2">
        <span>{t('revision.section')}</span>
        {edit.section !== undefined && (
          <button
            type="button"
            onClick={() => change({ ...edit, section: undefined })}
            className="text-xs font-medium text-accent-fg hover:underline"
          >
            {t('revision.restore')}
          </button>
        )}
      </span>
      <input
        aria-label={t('revision.section')}
        aria-invalid={[...sectionValue.trim()].length > 64 || /[\r\n<>{}[\]]/.test(sectionValue)}
        className={inputStyle}
        placeholder={t('revision.sectionPlaceholder')}
        value={sectionValue}
        onChange={e => {
          const next = e.target.value;
          change({ ...edit, section: next.trim() === (block.section ?? '') ? undefined : next });
        }}
      />
    </label>}
    <label className="grid gap-1">{t('revision.proposal')}
      <textarea className={inputStyle} rows={2} placeholder={t('revision.unchanged')} value={edit.takeaway ?? ''}
        onChange={e => change({ ...edit, takeaway: e.target.value || undefined })} />
    </label>
  </section>;
}

function reviewedEdit(block: RevisionBlock | undefined, edit: ProposalEdit): ProposalEdit | null {
  if (!block) return null;
  const title = edit.title?.trim();
  const takeaway = edit.takeaway?.trim();
  const section = edit.section !== undefined ? edit.section.trim() : undefined;
  const out = {
    ...edit,
    title: title === block.title ? undefined : title || undefined,
    takeaway: takeaway === block.takeaway ? undefined : takeaway || undefined,
    width: edit.width === block.width ? undefined : edit.width,
    hidden: edit.hidden === Boolean(block.hidden) ? undefined : edit.hidden,
    section: section === undefined || section === (block.section ?? '') ? undefined : section,
    kind: block.type === 'chart' && edit.kind === ((block.data as ChartBlockData | undefined)?.kind ?? 'line') ? undefined : edit.kind,
  };
  return Object.entries(out).some(([k, value]) => k !== 'key' && value !== undefined) ? out : null;
}

function RevisionDialog({ scope, reply }: { scope: EditScope; reply: string }) {
  const { t } = useTranslation('assistant');
  const client = useQueryClient();
  const me = useMe();
  const { id, version, keys } = scope;
  const [open, setOpen] = useState(false);
  const [plan] = useState(() => parseReportProposal(reply, scope));
  const [draftEdits, setDraft] = useState<ProposalEdit[]>();
  const snapshot = usePageDetail(id, version, open);
  const page = snapshot.data;
  const blocks = new Map(page?.snapshot.blocks.map(b => [b.key, b]));
  const proposal = plan.mode === 'proposal' && plan.edits.every(e => matchesBlock(e, blocks.get(e.key))) ? plan.edits : undefined;
  const draft = draftEdits ?? proposal ?? keys.map(key => ({ key }));
  const edits = draft.map(edit => reviewedEdit(blocks.get(edit.key), edit)).filter(edit => edit !== null);
  const route = '/pages/' + id + '/revisions';
  const preview = useMutation({
    mutationFn: (batch: ProposalEdit[]) => api<VersionDiff>(route + '/preview', { method: 'POST', body: { version, edits: batch } }),
    retry: false,
  });
  const save = useMutation({
    mutationFn: (batch: ProposalEdit[]) => api<{ version: number }>(route, { method: 'POST', body: { version, edits: batch } }),
    retry: false,
    onSuccess: () => {
      setOpen(false);
      void client.invalidateQueries({ queryKey: ['pages'] });
    },
  });
  if (save.data) return <a className="text-xs font-medium text-accent-fg hover:underline"
    href={'/reports/' + id + '/diff?from=' + version + '&to=' + save.data.version}>{t('revision.diff', { version: save.data.version })}</a>;
  const error = preview.error ?? save.error;
  const denied = error instanceof ApiError && [401, 403, 404].includes(error.status);
  const checking = snapshot.isPending || snapshot.isFetching || me.isPending;
  const eligible = !checking && !snapshot.isError && !me.isError && !denied &&
    page && page.id === id && page.version === version && page.kind === 'conversation' && page.visibility === 'private' && !page.partial &&
    page.owner_id === me.data?.id && page.status !== 'confirmed' && !page.snapshot.header.confirmed_at &&
    page.snapshot.header.review !== 'confirmed' && draft.every(e => blocks.has(e.key));
  const conflict = page && page.current_version !== version || error instanceof ApiError && error.status === 409;
  const pending = preview.isPending || save.isPending;
  const invalidText = page && edits.some(e => (e.title && [...e.title].length > revisionTitleLimit(blocks.get(e.key)!.type, page.language))
    || (e.takeaway && [...e.takeaway].length > 240)
    || (e.section && ([...e.section].length > 64 || /[\r\n<>{}[\]]/.test(e.section)))
    || /[\r\n{}[\]]/.test((e.title ?? '') + (e.takeaway ?? '')));
  const ready = preview.data && preview.variables && preview.data.from === version && preview.data.to === version + 1 &&
    preview.data.blocks.length > 0 && !preview.data.partial;
  function resetReview() {
    preview.reset();
    save.reset();
  }
  return <>
    <Button size="sm" variant="ghost" onClick={() => {
      resetReview();
      setDraft(undefined);
      // A pinned version is cached, but its access and current_version can change.
      if (snapshot.data) void snapshot.refetch();
      setOpen(true);
    }}>
      {t('revision.review')} · #{id} v{version}
    </Button>
    <Dialog open={open} onOpenChange={next => { if (!pending) setOpen(next); }}>
      <DialogContent title={ready ? t('revision.preview') : t('revision.review')}
        description={t('followup.report', scope)} size={ready ? 'xl' : 'lg'} className="!max-h-[min(86dvh,860px)] !gap-4 !overflow-hidden">
        <div className="min-h-0 overflow-y-auto overscroll-contain pr-1 text-[13px] leading-5 [overflow-wrap:anywhere]" key={ready ? 'preview' : 'form'}>
          {checking ? <p>{t('common:loading')}</p> :
            !eligible ? <p role="alert">{t('revision.private')}</p> :
            conflict ? <a className="block text-warn underline" href={'/reports/' + id}>{t('revision.conflict')}</a> :
            ready ? <div className="ui-reveal grid min-w-0 gap-3">
              <p className="m-0 text-muted">{t('revision.previewHint')}</p>
              <Suspense fallback={<p>{t('common:loading')}</p>}>
                {preview.data.blocks.map(change => <DiffCard key={change.key} change={change} from={version} to={version+1}
                  previousIssue={false} viewMode="side-by-side" timezone={page.snapshot.timezone} />)}
              </Suspense>
            </div> :
            <fieldset disabled={pending} className="m-0 min-w-0 border-0 p-0">
              {plan.mode !== 'manual' && !proposal && <p role="alert" className="text-warn">{t('revision.invalidProposal')}</p>}
              {draft.map(edit => <RevisionInput key={edit.key} id={id} version={version} block={blocks.get(edit.key)!} edit={edit}
                language={page.language} timezone={page.snapshot.timezone}
                change={value => { resetReview(); setDraft(old => (old ?? draft).map(e => e.key === edit.key ? value : e)); }} />)}
              <p className={invalidText ? 'text-xs text-warn' : 'text-xs text-muted'}>{t('revision.limit')}</p>
            </fieldset>}
          {eligible && !conflict && (error || preview.data && !ready) && <p role="alert" className="text-bad">{t('revision.failed')}</p>}
        </div>
        <DialogFooter>
          <Button variant="ghost" disabled={pending} onClick={() => setOpen(false)}>{t('convert.cancel')}</Button>
          {ready && eligible && !conflict && <Button disabled={pending} onClick={resetReview}>{t('revision.back')}</Button>}
          {ready ? <Button variant="primary" disabled={!eligible || !!conflict || pending} loading={save.isPending}
            onClick={() => save.mutate(preview.variables)}>{t('revision.apply')}</Button> :
            <Button variant="primary" disabled={!edits.length || invalidText || !eligible || !!conflict || pending} loading={preview.isPending}
              onClick={() => preview.mutate(edits)}>{t('revision.preview')}</Button>}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </>;
}

export function ReportRevisions({ refs, reply }: { refs: ReportSelectionRef[]; reply: string }) {
  return editScopes(refs).map(scope => <RevisionDialog key={scope.id + '/' + scope.version} scope={scope} reply={reply} />);
}
