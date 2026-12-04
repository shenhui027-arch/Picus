import { ArrowDownToLine, ArrowUpFromLine, History, Server, ShieldAlert, ShieldCheck, UserRound, Video } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDuration } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Monogram, Swap, Switch, ToggleChips, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import type { ActionRequest, TerminalChoice } from '../actions/api';
import type { Device } from '../devices/api';
import { approveDurations, defaultMinutes } from './api';
import { PrivilegeNote } from './parts';

/** What a terminal request asks for, read from its params (all strings). */
export function askOf(request: Pick<ActionRequest, 'params'>) {
  const p = request.params;
  return {
    root: p.root === 'true',
    minutes: Number(p.minutes) || defaultMinutes,
    upload: p.upload === 'true',
    download: p.download === 'true',
    user: p.user ?? '',
    shell: p.shell ?? '',
    privileged: p.privileged === 'true',
    /** The change the window records into, 0 when none. */
    changeId: Number(p.change_id) > 0 ? Number(p.change_id) : 0,
  };
}

/** Why root cannot be granted on this device now, '' when it can: the owner did not allow it, or the Edge cannot open root shells (helper gone). */
export function useRootBlock(): (device: Device | undefined) => string {
  const { t } = useTranslation('terminal', { keyPrefix: 'card' });
  return device => {
    const scope = device?.facts.terminal;
    if (scope?.root) return '';
    return scope?.root_unavailable ? t('rootBroken') : t('rootOff');
  };
}

// How the usual distribution ids are written; anything else shows as the Edge reported it.
const systemNames: Record<string, string> = {
  ubuntu: 'Ubuntu', debian: 'Debian', centos: 'CentOS', rhel: 'RHEL', redhat: 'Red Hat', rocky: 'Rocky', almalinux: 'AlmaLinux',
  fedora: 'Fedora', opensuse: 'openSUSE', sles: 'SLES', kylin: 'Kylin', neokylin: 'NeoKylin', uos: 'UOS', openeuler: 'openEuler', anolis: 'Anolis',
};

/** The host line: name, then the address and the system, quietly. */
function Host({ name, device }: { name: string; device?: Device }) {
  const facts = device?.facts;
  const platform = facts?.platform ? systemNames[facts.platform.toLowerCase()] ?? facts.platform : '';
  const system = facts ? [platform, facts.platform_version].filter(Boolean).join(' ') || facts.os : '';
  const sub = [device?.primary_ip, system].filter(Boolean).join(' · ');
  return (
    <div className="flex min-w-0 flex-1 items-center gap-3">
      <span aria-hidden className="grid size-9 shrink-0 place-items-center rounded-lg border border-line bg-panel-2 text-muted"><Server size={16} /></span>
      <div className="min-w-0">
        <p className="m-0 truncate font-mono text-[13px] font-semibold leading-5" title={name}>{name}</p>
        {sub && <p className="m-0 truncate text-xs leading-4 text-muted tabular-nums" title={sub}>{sub}</p>}
      </div>
    </div>
  );
}

/** Who the shells run as: a red-edged `root` mark, or the system user in quiet monospace. */
export function Identity({ root, user, demoted = false, size = 'md' }: { root: boolean; user: string; demoted?: boolean; size?: 'sm' | 'md' }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'card' });
  const pad = size === 'sm' ? 'h-5 px-1.5 text-[11px]' : 'h-6 px-2 text-xs';
  if (root) {
    return (
      <span className={cx('inline-flex shrink-0 items-center gap-1 rounded-md border border-bad-line bg-bad-soft font-mono font-semibold text-bad-text', pad)}>
        <ShieldAlert size={size === 'sm' ? 11 : 12} aria-hidden />root
      </span>
    );
  }
  return (
    <span className="inline-flex shrink-0 items-center gap-1.5">
      <span className={cx('inline-flex items-center gap-1 rounded-md border border-line bg-panel-2 font-mono text-muted', pad)}>
        <UserRound size={size === 'sm' ? 11 : 12} aria-hidden />{user || '—'}
      </span>
      {demoted && <span className="text-xs text-dim max-sm:hidden">{t('demoted')}</span>}
    </span>
  );
}

function Cell({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0 px-4 py-2.5">
      <dt className="text-xs leading-4 text-dim">{label}</dt>
      <dd className="m-0 mt-1 truncate text-[13px] leading-5">{children}</dd>
    </div>
  );
}

/** The directions of file transfer, or a quiet "no files". */
function Files({ upload, download }: { upload: boolean; download: boolean }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'scope' });
  if (!upload && !download) return <span className="text-dim">{t('noTransfer')}</span>;
  return (
    <span className="inline-flex items-center gap-2.5">
      {upload && <span className="inline-flex items-center gap-1"><ArrowUpFromLine size={12} aria-hidden />{t('upload')}</span>}
      {download && <span className="inline-flex items-center gap-1"><ArrowDownToLine size={12} aria-hidden />{t('download')}</span>}
    </span>
  );
}

/** What is always on for a terminal, whatever anyone chooses. */
function AlwaysOn() {
  const { t } = useTranslation('terminal', { keyPrefix: 'card' });
  return (
    <span className="inline-flex items-center gap-3 text-dim">
      <span className="inline-flex items-center gap-1"><Video size={12} aria-hidden />{t('recorded')}</span>
      <span className="inline-flex items-center gap-1"><ShieldCheck size={12} aria-hidden />{t('audited')}</span>
    </span>
  );
}

/** A restrained warning that root was asked for, inside the card. */
export function RootRisk({ className = '' }: { className?: string }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'card' });
  return (
    <p role="note" className={cx('m-0 flex items-start gap-2 border-l-2 border-bad bg-bad-soft px-3.5 py-2 text-xs leading-[18px] text-bad-text', className)}>
      <ShieldAlert size={13} aria-hidden className="mt-px shrink-0" />{t('rootRisk')}
    </p>
  );
}

/**
 * A terminal request as one card: the host, who the shells run as, who asked and when, for how long, why, which file
 * directions. Once decided it shows what was granted; a request for root carries its risk in the card itself.
 */
export function TerminalCard({ request, device, reason = true, choice, className = '' }: {
  request: ActionRequest; device?: Device; reason?: boolean;
  /** What the approver is choosing right now: the card shows the window that approving would open. */
  choice?: Grant;
  className?: string;
}) {
  const { t } = useTranslation('terminal', { keyPrefix: 'card' });
  const timezone = useTimezone();
  const ask = askOf(request);
  const decided = request.status !== 'pending' && request.status !== 'rejected' && request.granted_upload !== undefined;
  // An approved window's length is its own; it may be shorter than asked.
  const grant: Grant = choice ?? (decided ? {
    root: !!request.granted_root, upload: !!request.granted_upload, download: !!request.granted_download,
    minutes: request.decided_at && request.execute_by ? Math.round((Date.parse(request.execute_by) - Date.parse(request.decided_at)) / 60_000) : ask.minutes,
  } : ask);
  const { root, upload, download, minutes } = grant;
  const changed = !!choice || decided;
  const requester = request.requested_by_name || request.requested_by;
  return (
    <section className={cx('motion-base overflow-hidden rounded-xl border bg-panel transition-colors', root ? 'border-bad-line' : 'border-line', className)}>
      <header className="flex items-center gap-3 px-4 py-3">
        <Host name={request.device_name} device={device} />
        <Swap token={root ? 'root' : 'user'}><Identity root={root} user={ask.user} demoted={changed && ask.root && !root} /></Swap>
      </header>
      <div aria-hidden={!root} className={cx('motion-base grid transition-[grid-template-rows,opacity]', root ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0')}>
        <div className="overflow-hidden"><RootRisk /></div>
      </div>
      {!root && ask.privileged && <PrivilegeNote user={ask.user} groups={device?.facts.terminal?.privileged_groups} className="mx-4 mb-3 text-xs" />}
      <dl className="m-0 grid grid-cols-3 divide-x divide-line border-t border-line">
        <Cell label={t('requester')}>
          <span className="inline-flex min-w-0 items-center gap-1.5"><Monogram name={requester} size="sm" round /><span className="truncate">{requester}</span></span>
        </Cell>
        <Cell label={t('requestedAt')}><Ago at={request.created_at} timezone={timezone} className="tabular-nums" /></Cell>
        <Cell label={t('duration')}>
          <span className="tabular-nums">{formatDuration(minutes * 60_000)}</span>
          {changed && minutes < ask.minutes && <span className="ml-1.5 text-xs text-dim line-through tabular-nums">{formatDuration(ask.minutes * 60_000)}</span>}
        </Cell>
      </dl>
      {reason && request.reason && (
        <p className="m-0 whitespace-pre-line break-words border-t border-line px-4 py-3 text-[13px] leading-[22px]">{request.reason}</p>
      )}
      <footer className="flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t border-line bg-panel-2/40 px-4 py-2 text-xs text-muted">
        <Files upload={upload} download={download} />
        {ask.changeId > 0 && (
          <Link to={`/changes/${ask.changeId}`} className="inline-flex items-center gap-1 text-accent-fg hover:underline">
            <History size={12} aria-hidden />{t('recordsChange', { id: ask.changeId })}
          </Link>
        )}
        <span className="ml-auto"><AlwaysOn /></span>
      </footer>
    </section>
  );
}

/** What a window grants: who the shells run as, for how long, which file directions. */
interface Grant { root: boolean; minutes: number; upload: boolean; download: boolean }

/** The approver's choices, starting from what was asked. */
export function useTerminalChoice(request: ActionRequest, rootAllowed: boolean) {
  const ask = askOf(request);
  const [root, setRoot] = useState(ask.root && rootAllowed);
  const [minutes, setMinutes] = useState(ask.minutes);
  const [upload, setUpload] = useState(ask.upload);
  const [download, setDownload] = useState(ask.download);
  const [limited, setLimited] = useState(false);
  const [limit, setLimit] = useState('');
  const limitValue = Number(limit);
  const limitBad = (upload || download) && limited && !(Number.isInteger(limitValue) && limitValue >= 1 && limitValue <= 10000);
  const choice: TerminalChoice = {
    ...(ask.root ? { root } : {}),
    ...(minutes !== ask.minutes ? { minutes } : {}),
    ...(ask.upload ? { upload } : {}),
    ...(ask.download ? { download } : {}),
    ...((upload || download) && limited && !limitBad ? { max_transfers: limitValue } : {}),
  };
  return { ask, root, setRoot, minutes, setMinutes, upload, setUpload, download, setDownload, limited, setLimited, limit, setLimit, limitBad, choice };
}

type ChoiceState = ReturnType<typeof useTerminalChoice>;

function Row({ label, id, children }: { label: string; id: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[72px_minmax(0,1fr)] items-start gap-3">
      <span id={id} className="pt-1 text-[13px] text-muted">{label}</span>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

/** What the approver may set: root or not (when root was asked), a shorter window, fewer file directions, a transfer cap. */
export function TerminalChoiceFields({ state, rootBlock }: { state: ChoiceState; rootBlock: string }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'card' });
  const { t: ts } = useTranslation('terminal', { keyPrefix: 'scope' });
  const { ask } = state;
  const shorter = approveDurations.filter(value => value < ask.minutes);
  const files = ask.upload || ask.download;
  const rootOption = (
    <span className="inline-flex items-center gap-1 font-mono"><ShieldAlert size={12} aria-hidden />root</span>
  );
  return (
    <div className="flex flex-col gap-3.5">
      {ask.root && (
        <Row label={t('runAs')} id="choice-identity">
          <div className="flex flex-col gap-1.5">
            <div role="radiogroup" aria-labelledby="choice-identity" className="inline-flex w-fit rounded-lg border border-line-strong bg-bg p-0.5">
              {[{ value: true, label: rootOption, disabled: !!rootBlock }, { value: false, label: <span className="inline-flex items-center gap-1 font-mono"><UserRound size={12} aria-hidden />{ask.user}</span>, disabled: false }].map(option => {
                const on = state.root === option.value;
                const button = (
                  <button
                    key={String(option.value)} type="button" role="radio" aria-checked={on} disabled={option.disabled}
                    onClick={() => state.setRoot(option.value)}
                    className={cx(
                      'motion-fast inline-flex h-7 items-center rounded-md px-3 text-[13px] transition-[background-color,color,box-shadow] disabled:cursor-not-allowed disabled:opacity-45',
                      on ? (option.value ? 'bg-bad-soft text-bad-text shadow-[inset_0_0_0_1px_var(--color-bad-line)]' : 'bg-panel-2 text-fg shadow-[inset_0_0_0_1px_var(--color-line-strong)]') : 'text-muted hover:text-fg',
                    )}
                  >
                    {option.label}
                  </button>
                );
                return option.disabled ? <Tooltip key="root" content={rootBlock}><span tabIndex={0} className="inline-flex rounded-md [&>button]:pointer-events-none">{button}</span></Tooltip> : button;
              })}
            </div>
            {rootBlock ? <p className="m-0 text-xs leading-[18px] text-dim">{rootBlock}</p>
              : !state.root && <p className="ui-reveal m-0 text-xs leading-[18px] text-dim">{t('demotedHint', { user: ask.user })}</p>}
          </div>
        </Row>
      )}
      <Row label={t('duration')} id="choice-minutes">
        <ToggleChips
          single aria-labelledby="choice-minutes" value={[String(state.minutes)]}
          options={[
            ...shorter.map(value => ({ value: String(value), label: formatDuration(value * 60_000) })),
            { value: String(ask.minutes), label: t('asAsked', { duration: formatDuration(ask.minutes * 60_000) }) },
          ]}
          onChange={([next]) => state.setMinutes(Number(next))}
        />
      </Row>
      {files && (
        <Row label={t('files')} id="choice-files">
          <div className="flex flex-col gap-2 pt-0.5">
            <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-[13px]">
              {ask.upload && <label className="inline-flex items-center gap-2"><Switch checked={state.upload} onCheckedChange={state.setUpload} /><ArrowUpFromLine size={13} aria-hidden className="text-muted" />{ts('upload')}</label>}
              {ask.download && <label className="inline-flex items-center gap-2"><Switch checked={state.download} onCheckedChange={state.setDownload} /><ArrowDownToLine size={13} aria-hidden className="text-muted" />{ts('download')}</label>}
            </div>
            {(state.upload || state.download) && (
              <div className="ui-reveal flex flex-wrap items-center gap-2 text-[13px]">
                <span id="choice-limit" className="text-muted">{t('transfers')}</span>
                <ToggleChips
                  single aria-labelledby="choice-limit" value={[state.limited ? 'limited' : 'unlimited']}
                  options={[{ value: 'unlimited', label: t('unlimited') }, { value: 'limited', label: t('limited') }]}
                  onChange={([next]) => state.setLimited(next === 'limited')}
                />
                {state.limited && (
                  <input
                    type="number" min={1} max={10000} step={1} inputMode="numeric" autoFocus placeholder="1–10000" value={state.limit}
                    onChange={event => state.setLimit(event.target.value)} aria-label={t('transfers')} aria-invalid={state.limitBad}
                    className={cx('ui-reveal h-7 w-24 rounded-md border bg-bg px-2 text-[13px] tabular-nums placeholder:text-dim', state.limitBad && state.limit ? 'border-bad' : 'border-line-strong')}
                  />
                )}
                {state.limitBad && state.limit !== '' && <span role="alert" className="text-xs text-bad">{t('limitInvalid')}</span>}
              </div>
            )}
          </div>
        </Row>
      )}
    </div>
  );
}
