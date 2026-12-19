import type { TFunction } from 'i18next';
import { ChevronRight, MoreHorizontal } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import i18n from '../../i18n';
import { formatDateTime, formatNumber, formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Button, ConfirmDialog, CopyButton, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, EmptyState, IconButton, InfoTip, Panel, StatusPill, Swap, toast, Tooltip } from '../../ui';
import { useEmbedding } from '../llm/api';
import { InputLimit } from '../llm/parts';
import { useIndexAction, useVectorIndex, type IndexAction, type IndexCheck, type IndexCounts, type IndexSource, type IndexSpace, type VectorIndex } from './api';
import { indexTone, useKnowledgeAccess } from './common';

const countKeys: (keyof IndexCounts)[] = ['indexed', 'pending', 'retrying', 'slow', 'gave_up', 'excluded'];
const sourceCountKeys = ['indexed', 'pending', 'retrying', 'slow', 'gave_up', 'excluded'] as const;

export const percent = (value: number) => formatPercent(Number.isFinite(value) ? Math.min(Math.max(value, 0), 1) : null);

/** A reason code in words (search results use the same codes); an unknown code is shown as it is. */
export function useReasonText() {
  const { t } = useTranslation('knowledge');
  return (code: string) => (code ? t(`semantic.reason.${code}`, { defaultValue: code }) : '');
}

/** How much of the knowledge base has a vector: a bar that grows by transform, so a refresh never jumps. */
function Coverage({ value, className = '' }: { value: number; className?: string }) {
  const { t } = useTranslation('knowledge');
  const clamped = Math.min(Math.max(value, 0), 1);
  const label = percent(value);
  return (
    <span className={`flex items-center gap-2 ${className}`}>
      <span role="progressbar" aria-label={t('index.coverage')} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(clamped * 100)} aria-valuetext={label} className="h-1.5 min-w-16 flex-1 overflow-hidden rounded-full bg-panel-2">
        <span className="motion-slow block h-full origin-left rounded-full bg-accent transition-transform" style={{ transform: `scaleX(${clamped})` }} />
      </span>
      <span className="w-14 shrink-0 text-right text-xs tabular-nums text-muted">{label}</span>
    </span>
  );
}

function Counts({ counts }: { counts: IndexCounts }) {
  const { t } = useTranslation('knowledge');
  return (
    <dl className="grid grid-cols-3 gap-x-4 gap-y-2 sm:grid-cols-6">
      {countKeys.map(key => (
        <div key={key} className="min-w-0">
          <dt className="flex h-5 items-center gap-0.5 truncate text-xs text-dim">{t(`index.counts.${key}`)}{key === 'slow' && <InfoTip>{t('index.slowTip')}</InfoTip>}</dt>
          <dd className={`text-base font-semibold tabular-nums ${key === 'gave_up' && counts[key] > 0 ? 'text-bad-text' : (key === 'retrying' || key === 'slow') && counts[key] > 0 ? 'text-warn' : ''}`}>{formatNumber(counts[key] ?? 0)}</dd>
        </div>
      ))}
    </dl>
  );
}

function sourceName(t: TFunction<'knowledge'>, source: IndexSource): string {
  return t(`index.source.${source.source}`);
}

/** What an inspection did, in one line: what it collected and removed, and whether the index was rebuilt or hash spot checks disagreed. */
function checkSummary(t: TFunction<'knowledge'>, check: IndexCheck | null | undefined): string {
  if (!check) return t('index.done.check');
  const parts = [t('index.check.collected', { n: check.collected }), t('index.check.badDimensions', { n: check.bad_dimensions }), t(check.index_rebuilt ? 'index.check.rebuilt' : check.index_queued ? 'index.check.queued' : 'index.check.notRebuilt'), t('index.check.keyMismatches', { count: check.key_mismatches, n: check.key_mismatches })];
  if (check.incomplete) parts.push(t('index.check.incomplete'));
  return parts.join(t('index.check.separator'));
}

/** Inline hint for admins when no embedding model is configured (`state === 'off'`). */
export function VectorIndexOffInline() {
  const { t } = useTranslation('knowledge');
  const { canManageRepos: admin } = useKnowledgeAccess();
  const index = useVectorIndex();
  const data = index.data;
  if (!admin || !data || data.state !== 'off') return null;
  return (
    <span className="ml-auto inline-flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted">
      <span className="inline-flex items-center gap-1">{t('index.off')}<InfoTip>{t('index.offTip')}</InfoTip></span>
      <Link to="/settings/models" className="motion-fast text-accent-fg no-underline transition-colors hover:text-accent-text">{t('index.toSettings')}</Link>
    </span>
  );
}

/** The vector index: its state, how far along it is, what is left out, and what to do about it. Admins also get the actions. */
export function VectorIndexPanel({ hideOff = false }: { hideOff?: boolean } = {}) {
  const { t } = useTranslation('knowledge');
  const { canManageRepos: admin } = useKnowledgeAccess();
  const timezone = useTimezone();
  const index = useVectorIndex();
  const run = useIndexAction();
  const reasonText = useReasonText();
  // A rebuild sends everything to the addresses configured now, not to the ones recorded on the space.
  const embedding = useEmbedding(admin);
  const [confirming, setConfirming] = useState<{ action: IndexAction; space?: IndexSpace } | null>(null);
  const [showErrors, setShowErrors] = useState(false);
  const [expanded, setExpanded] = useState(false);
  // The dialog keeps its words while it fades out.
  const [shown, setShown] = useState<{ action: IndexAction; host: string }>({ action: 'rebuild', host: '' });

  const data = index.data;
  // Only an admin can act on a failure; everyone else keeps the page as it was.
  if (index.isError && !data) return admin ? <Panel title={t('index.title')}><EmptyState tone="bad" title={index.error.message} action={<Button size="sm" onClick={() => index.refetch()}>{t('retry')}</Button>} /></Panel> : null;
  // Nothing set up: only an admin can do something about it, and a line is enough. While loading,
  // an admin holds that line's height and everyone else nothing, so the basic mode (the usual case
  // without a GPU) does not move the page when the answer comes.
  if (!data || data.state === 'off') {
    if (!admin || hideOff) return null;
    return (
      <p aria-hidden={!data} className={`flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px] text-muted ${data ? '' : 'invisible'}`}>
        <span className="inline-flex items-center gap-1">{t('index.off')}<InfoTip>{t('index.offTip')}</InfoTip></span>
        <Link to="/settings/models" tabIndex={data ? undefined : -1} className="motion-fast text-accent-fg no-underline transition-colors hover:text-accent-text">{t('index.toSettings')}</Link>
      </p>
    );
  }

  const active = data.spaces.find(space => space.state === 'active');
  // A build the configuration moved away from is not being built any more: it never takes the
  // "building" slot, so it cannot show a progress bar or a switch button.
  const building = data.spaces.find(space => space.state === 'building' && !space.abandoned_at);
  const abandoned = data.spaces.find(space => space.state === 'building' && space.abandoned_at);
  const retired = data.spaces.find(space => space.state === 'retired' && space.rollback_until && new Date(space.rollback_until).getTime() > Date.now());
  const main = active ?? building ?? abandoned ?? data.spaces[0];
  const side = active && building ? building : undefined;

  const ask = (action: IndexAction, space?: IndexSpace) => {
    const config = embedding.data;
    const configured = config?.model_id != null ? [config.host, config.batch_model_id !== null ? config.batch_host : ''].filter(Boolean).join(' · ') : '';
    setShown({ action, host: action === 'rebuild' && configured ? configured : (space ?? main)?.host || data.pending?.host || '' });
    setConfirming({ action, space });
  };
  const submit = (action: IndexAction, space?: IndexSpace) => {
    run.mutate({ action, space_id: space?.id }, {
      onSuccess: data => {
        setConfirming(null);
        if (action === 'check') toast({ title: checkSummary(t, data.last_check), tone: data.last_check && (data.last_check.key_mismatches > 0 || data.last_check.bad_dimensions > 0 || data.last_check.incomplete) ? 'warn' : 'ok' });
        else if (action === 'retry' || action === 'recheck') toast({ title: t(`index.done.${action}`), tone: 'ok' });
      },
      onError: error => {
        setConfirming(null);
        toast({ title: error.message, tone: 'bad' });
      },
    });
  };

  const menu = admin && (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <IconButton tooltip={false} label={t('index.actions')} disabled={run.isPending}><MoreHorizontal size={16} aria-hidden /></IconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuItem onSelect={() => submit('retry')}>{t('index.action.retry')}</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => submit('recheck')}>{t('index.action.recheck')}</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => submit('check')}>{t('index.action.check')}</DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem tone="danger" onSelect={() => ask('rebuild', main)}>{t('index.action.rebuild')}</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );

  const hasPaused = Boolean(main?.paused_until && new Date(main.paused_until).getTime() > Date.now());
  const hasMismatch = data.spaces.some(space => space.fingerprint_mismatch_at && !space.abandoned_at);
  const hasExtensionWarn = !data.extension.available && Boolean(data.extension.command || data.extension.package_too_old);
  const healthyReady =
    data.state === 'ready' &&
    !side &&
    !abandoned &&
    !retired &&
    !data.unconfirmed_host &&
    !data.pending &&
    data.errors.length === 0 &&
    !hasExtensionWarn &&
    !hasMismatch &&
    !main?.unreachable_since &&
    !main?.last_check?.incomplete &&
    !(main?.last_error && main.last_error_code !== 'fingerprint_mismatch') &&
    !hasPaused;
  const showBody = !healthyReady || expanded;

  return (
    <Panel
      title={healthyReady ? (
        <button
          type="button"
          aria-expanded={showBody}
          onClick={() => setExpanded(v => !v)}
          className="motion-fast -ml-1 flex min-w-0 items-center gap-1.5 rounded-md px-1 py-0.5 text-left transition-colors hover:bg-panel-2"
        >
          <ChevronRight size={14} aria-hidden className={`motion-fast shrink-0 text-dim transition-transform ${showBody ? 'rotate-90' : ''}`} />
          <span className="truncate">{t('index.title')}</span>
          {main && !showBody && (
            <span className="ml-1 hidden truncate font-mono text-xs font-normal text-dim sm:inline">
              {main.model} · {percent(main.coverage)}
            </span>
          )}
        </button>
      ) : t('index.title')}
      actions={
        <>
          <StateLabel data={data} main={main} reasonText={reasonText} />
          {menu}
        </>
      }
    >
      {showBody && (
      <>
      <div className="flex flex-col gap-4 px-4 py-4">
        <>
          {!data.extension.available && (data.extension.command || data.extension.package_too_old) && <ExtensionHint extension={data.extension} />}
          {main && !main.abandoned_at && (
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
              <span className="min-w-0 truncate font-mono text-[13px]">{main.model}</span>
              {(main.host || main.batch_host) && <span className="min-w-0 truncate text-xs text-dim">{[main.host, main.batch_host && t('index.batch', { host: main.batch_host })].filter(Boolean).join(' · ')}</span>}
              <Coverage value={main.coverage} className="min-w-[200px] flex-1" />
              <InputLimit source={main.input_limit_source} tokens={main.max_input_tokens} className="basis-full" />
            </div>
          )}
          {main && !main.abandoned_at && <Counts counts={main.counts} />}
          {/* An abandoned build is not written to any more: its mismatch needs no answer. */}
          {data.spaces.filter(space => space.fingerprint_mismatch_at && !space.abandoned_at).map(space => (
            <MismatchNotice key={space.id} space={space} admin={admin} busy={run.isPending} onAccept={() => ask('accept', space)} onRebuild={() => ask('rebuild', space)} />
          ))}
          {main?.unreachable_since && (
            <p role="status" className="text-[13px] text-warn">{t('index.unreachable', { time: formatDateTime(main.unreachable_since, timezone, { dateStyle: 'medium', timeStyle: 'short' }) })}</p>
          )}
          {/* A scheduled inspection that ran out of time says so here too, not only in the toast of a manual one. */}
          {main?.last_check?.incomplete && <p role="status" className="text-xs leading-5 text-warn">{t('index.check.incomplete')}</p>}
          {/* With one space there are no cards: its notice goes here. */}
          {main && !main.abandoned_at && !(side && active) && <SpaceNotice space={main} timezone={timezone} ownLine />}
          {data.unconfirmed_host && (
            <p role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px] leading-5 text-warn">
              <span className="min-w-0 break-all">{t('index.unconfirmedHost', { host: data.unconfirmed_host })}</span>
              {admin && <Link to="/settings/models" className="motion-fast shrink-0 text-accent-fg no-underline transition-colors hover:text-accent-text">{t('index.confirmHost')}</Link>}
            </p>
          )}
          {data.pending && !data.unconfirmed_host && (
            <p role="status" className="break-words text-xs leading-5 text-warn">
              {data.pending.error
                ? t('index.pending.failed', { model: data.pending.model, reason: noticeText(t, data.pending.error, data.pending.error_code, data.pending.error_params) })
                : t('index.pending.waiting', { model: data.pending.model })}
              {data.pending.error && data.pending.last_at && <> · <Ago at={data.pending.last_at} timezone={timezone} className="whitespace-nowrap" /></>}
            </p>
          )}
        </>

        {side && active && (
          <div className="ui-reveal grid gap-3 sm:grid-cols-2">
            <SpaceCard space={active} label={t('index.space.active')} timezone={timezone} ownLine={active.id === main?.id} />
            <SpaceCard
              space={side}
              label={t('index.space.building')}
              timezone={timezone}
              action={admin && side.can_switch && <Button size="sm" variant="primary" disabled={run.isPending} onClick={() => ask('switch', side)}>{t('index.action.switch')}</Button>}
            />
          </div>
        )}

        {abandoned && <AbandonedCard space={abandoned} timezone={timezone} />}

        {admin && retired?.rollback_until && (
          <div className="flex flex-wrap items-center gap-3 rounded-lg border border-line bg-bg px-3 py-2 text-[13px]">
            <span className="min-w-0 flex-1 text-muted">
              <span className="font-mono text-fg">{retired.model}</span> · {t('index.rollbackUntil', { time: formatDateTime(retired.rollback_until, timezone, { dateStyle: 'medium', timeStyle: 'short' }) })}
            </span>
            <Button size="sm" disabled={run.isPending} onClick={() => ask('rollback', retired)}>{t('index.action.rollback')}</Button>
          </div>
        )}
      </div>

      {data.sources.length > 0 && <Sources sources={data.sources} />}

      {data.errors.length > 0 && (
        <div className="border-t border-panel-2 px-4 py-3">
          <button type="button" aria-expanded={showErrors} onClick={() => setShowErrors(!showErrors)} className="motion-fast -mx-1 flex items-center gap-1.5 rounded-md px-1 py-0.5 text-[13px] font-medium transition-colors hover:bg-panel-2">
            <ChevronRight size={14} aria-hidden className={`motion-fast transition-transform ${showErrors ? 'rotate-90' : ''}`} />
            {t('index.errors')}
            <span className="font-normal tabular-nums text-dim">{data.errors.length}</span>
          </button>
          {showErrors && <ErrorList errors={data.errors.slice(0, 20)} timezone={timezone} />}
        </div>
      )}
      </>
      )}

      <ConfirmDialog
        open={confirming !== null}
        onOpenChange={open => !open && !run.isPending && setConfirming(null)}
        title={t(`index.confirm.${shown.action}.title`)}
        confirm={t(`index.confirm.${shown.action}.confirm`)}
        tone={shown.action === 'rebuild' ? 'danger' : 'primary'}
        pending={run.isPending}
        onConfirm={() => confirming && submit(confirming.action, confirming.space)}
      >
        {shown.action === 'rebuild' && !shown.host ? t('index.confirm.rebuild.bodyPlain') : t(`index.confirm.${shown.action}.body`, { host: shown.host })}
      </ConfirmDialog>
    </Panel>
  );
}

function StateLabel({ data, main, reasonText }: { data: VectorIndex; main: IndexSpace | undefined; reasonText: (code: string) => string }) {
  const { t } = useTranslation('knowledge');
  const label = data.state === 'partial' && main ? t('index.state.partial', { percent: percent(main.coverage) }) : t(`index.state.${data.state}`);
  const reason = data.state === 'unavailable' ? reasonText(data.reason || data.extension.reason || '') : '';
  return (
    <span className="flex items-center gap-1.5 text-xs font-normal">
      <Swap token={data.state}><StatusPill tone={indexTone[data.state]}>{label}</StatusPill></Swap>
      {reason && <span className="min-w-0 truncate text-bad-text">{reason}</span>}
    </span>
  );
}

/** What a DBA has to run when the database has no vector extension; one click copies it. */
function ExtensionHint({ extension }: { extension: VectorIndex['extension'] }) {
  const { t } = useTranslation('knowledge');
  const reasonText = useReasonText();
  const { reason, command = '' } = extension;
  return (
    <div className="flex flex-col gap-1.5 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5">
      {reason && <p className="text-[13px] font-semibold text-warn">{reason === 'extension_too_old' ? t('index.tooOld', { version: extension.version ?? '?', required: extension.required ?? '?' }) : reasonText(reason)}</p>}
      {extension.package_too_old && <p className="text-[13px] leading-5 text-fg">{t('index.packageTooOld', { version: extension.version ?? '?', required: extension.required ?? '?' })}</p>}
      {command && <div className="flex items-start gap-2">
        <code className="min-w-0 flex-1 break-all font-mono text-xs leading-5 text-fg">{command}</code>
        <CopyButton text={command} label={t('index.copy')} showText={false} size="xs" />
      </div>}
    </div>
  );
}

/** The service's vectors no longer match the ones the index was built with: search keeps working; an admin takes the new output as the truth or rebuilds. */
function MismatchNotice({ space, admin, busy, onAccept, onRebuild }: { space: IndexSpace; admin: boolean; busy: boolean; onAccept: () => void; onRebuild: () => void }) {
  const { t } = useTranslation('knowledge');
  const cosine = space.fingerprint_min_cosine;
  return (
    <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5">
      <p className="min-w-0 flex-1 text-[13px] leading-5 text-warn">
        {cosine === null ? t('index.mismatchPlain') : t('index.mismatch', { cosine: formatNumber(cosine, { minimumFractionDigits: 3, maximumFractionDigits: 4 }) })}
      </p>
      {admin && (
        <div className="flex gap-2">
          <Button size="sm" disabled={busy} onClick={onAccept}>{t('index.action.accept')}</Button>
          <Button size="sm" disabled={busy} onClick={onRebuild}>{t('index.action.rebuild')}</Button>
        </div>
      )}
    </div>
  );
}

/** What the platform noted on a space (the batch address fell back, the service is rate limiting, ...), in the user's language when it has a code, and until when the space is paused. */
function noticeText(t: TFunction<'knowledge'>, text: string, code: string | undefined, params: Record<string, string | number> = {}): string {
  const opts: Record<string, string | number> = params.removed != null ? { ...params, count: Number(params.removed) } : params;
  if (!code || !i18n.exists(`index.notice.${code}`, { ...opts, ns: 'knowledge' })) return text;
  let worded: string = t(`index.notice.${code === 'batch_mismatch' && params.min_cosine != null ? 'batch_mismatch_cosine' : code}`, opts);
  if (params.status != null) worded = t('index.notice.status', { text: worded, status: params.status });
  if (params.detail) worded = t('index.notice.detail', { text: worded, detail: params.detail });
  return worded;
}

function SpaceNotice({ space, timezone, ownLine = false }: { space: IndexSpace; timezone: string | undefined; ownLine?: boolean }) {
  const { t } = useTranslation('knowledge');
  const paused = space.paused_until && new Date(space.paused_until).getTime() > Date.now() ? space.paused_until : null;
  // A mismatch has its own notice with actions; so has an unreachable service, where the panel draws that line for this space (`ownLine`).
  const shown = space.last_error && space.last_error_code !== 'fingerprint_mismatch' && !(ownLine && space.unreachable_since && space.last_error_code === 'embedding_unreachable');
  if (!shown && !paused) return null;
  const text = noticeText(t, space.last_error, space.last_error_code, space.last_error_params);
  return (
    <p role="status" className="break-words text-xs leading-5 text-warn">
      {shown && text}
      {shown && space.last_error_at && <> · <Ago at={space.last_error_at} timezone={timezone} className="whitespace-nowrap" /></>}
      {shown && paused && ' · '}
      {paused && t('index.pausedUntil', { time: formatDateTime(paused, timezone, { timeStyle: 'short' }) })}
    </p>
  );
}

/** One of the two sets of vectors while a model change is under way. */
function SpaceCard({ space, label, timezone, action, ownLine }: { space: IndexSpace; label: string; timezone: string | undefined; action?: ReactNode; ownLine?: boolean }) {
  const { t } = useTranslation('knowledge');
  const { counts } = space;
  return (
    <section className="flex min-w-0 flex-col gap-2 rounded-lg border border-line bg-bg px-3 py-3">
      <div className="flex items-center gap-2">
        <span className="text-xs font-semibold text-dim">{label}</span>
        <Tooltip content={space.model}><span tabIndex={0} className="min-w-0 flex-1 truncate rounded-sm text-right font-mono text-[13px]">{space.model}</span></Tooltip>
      </div>
      <Coverage value={space.coverage} />
      <InputLimit source={space.input_limit_source} tokens={space.max_input_tokens} />
      <p className="flex flex-wrap gap-x-3 text-xs tabular-nums text-muted">
        <span>{t('index.dimensions', { n: space.dimensions })}</span>
        <span>{t('index.counts.indexed')} {formatNumber(counts.indexed)}</span>
        <span>{t('index.counts.pending')} {formatNumber(counts.pending)}</span>
        {counts.slow > 0 && <span className="text-warn">{t('index.counts.slow')} {formatNumber(counts.slow)}</span>}
        {counts.gave_up > 0 && <span className="text-bad-text">{t('index.counts.gave_up')} {formatNumber(counts.gave_up)}</span>}
      </p>
      {space.switch_block && (
        <p className="text-xs text-warn">
          {space.switch_block === 'left_out'
            ? t('index.switchBlock.left_out', { count: space.switch_left_out ?? counts.gave_up + counts.slow, n: space.switch_left_out ?? counts.gave_up + counts.slow, allowed: space.switch_allowed ?? 1 })
            : t('index.switchBlock.pending')}
        </p>
      )}
      <SpaceNotice space={space} timezone={timezone} ownLine={ownLine} />
      {action && <div className="flex justify-end">{action}</div>}
    </section>
  );
}

/** A half-built space the configuration no longer points at: what it holds (a count, never a percent that reads as done), and until when it is kept. Its old error is not shown: it was about a build nobody is running. */
function AbandonedCard({ space, timezone }: { space: IndexSpace; timezone: string | undefined }) {
  const { t } = useTranslation('knowledge');
  return (
    <section className="flex min-w-0 flex-col gap-1.5 rounded-lg border border-line bg-bg px-3 py-3">
      <div className="flex items-center gap-2">
        <span className="text-xs font-semibold text-dim">{t('index.space.abandoned')}</span>
        <Tooltip content={space.model}><span tabIndex={0} className="min-w-0 flex-1 truncate rounded-sm text-right font-mono text-[13px]">{space.model}</span></Tooltip>
      </div>
      <p className="text-xs tabular-nums text-muted">{t('index.abandoned.indexed', { count: space.counts.indexed, n: formatNumber(space.counts.indexed) })}</p>
      <p className="text-xs leading-5 text-muted">
        {!space.purge_at
          ? t('index.abandoned.keptWithActive')
          : new Date(space.purge_at).getTime() <= Date.now()
            ? t('index.abandoned.deletingSoon')
            : t('index.abandoned.keep', { time: formatDateTime(space.purge_at, timezone, { dateStyle: 'medium', timeStyle: 'short' }) })}
      </p>
    </section>
  );
}

/** The index by source: imported documents, case write-ups and each repository. */
function Sources({ sources }: { sources: IndexSource[] }) {
  const { t } = useTranslation('knowledge');
  return (
    <div className="overflow-x-auto border-t border-panel-2">
      <table className="w-full min-w-[560px] border-collapse text-[13px] leading-5">
        <thead className="text-left text-xs text-muted">
          <tr>
            <th scope="col" className="py-2 pl-4 pr-2 font-medium">{t('index.columns.source')}</th>
            <th scope="col" className="w-[200px] px-2 py-2 font-medium">{t('index.coverage')}</th>
            {sourceCountKeys.map(key => <th key={key} scope="col" className="px-2 py-2 text-right font-medium last:pr-4">{t(`index.counts.${key}`)}</th>)}
          </tr>
        </thead>
        <tbody className="tabular-nums">
          {sources.map(source => {
            return (
              <tr key={source.source} className="border-t border-panel-2">
                <td className="py-2 pl-4 pr-2">
                  <span className="flex items-center gap-2">
                    {sourceName(t, source)}
                  </span>
                </td>
                <td className="px-2 py-2"><Coverage value={source.coverage} /></td>
                {sourceCountKeys.map(key => <td key={key} className="px-2 py-2 text-right last:pr-4">{(source.counts[key] ?? 0) > 0 ? formatNumber(source.counts[key]) : <span className="text-dim">0</span>}</td>)}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function ErrorList({ errors, timezone }: { errors: VectorIndex['errors']; timezone: string | undefined }) {
  const { t } = useTranslation('knowledge');
  return (
    <ul className="ui-reveal mt-2 flex flex-col">
      {errors.map(item => (
        <li key={item.error} className="flex items-start gap-3 border-t border-panel-2 py-2 first:border-t-0">
          <div className="min-w-0 flex-1">
            <span className="break-all font-mono text-xs leading-5 text-bad-text">{item.error}</span>
            {item.documents && item.documents.length > 0 && (
              <ul className="mt-1 flex flex-col gap-0.5">
                {item.documents.map(doc => (
                  <li key={doc.id} className="min-w-0 truncate text-xs">
                    <Link to={`/knowledge/documents/${doc.id}`} className="motion-fast text-accent-fg no-underline transition-colors hover:text-accent-text">{doc.title}</Link>
                  </li>
                ))}
              </ul>
            )}
          </div>
          <span className="shrink-0 text-xs tabular-nums text-muted">{t('index.times', { count: item.count })}</span>
          <Ago at={item.last_at} timezone={timezone} className="w-16 shrink-0 text-right text-xs tabular-nums text-dim" />
        </li>
      ))}
    </ul>
  );
}
