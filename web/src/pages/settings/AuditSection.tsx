import { ChevronDown, ChevronUp } from 'lucide-react';
import type { TFunction } from 'i18next';
import { memo, useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Button, Count, Drawer, EmptyState, Pagination, Panel, SearchBox, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, SkeletonRows, Table, TableScroll, TBody, Td, Th, THead, Tooltip, Tr, useKept,
} from '../../ui';
import { cx } from '../../ui/cx';
import { auditPageSize, auditRanges, useAuditLog, type AuditRange, type AuditRow } from './api';
import { AuditCharts, useAuditSummaryAvailable } from './AuditCharts';

const AuditLogRow = memo(function AuditLogRow({
  row,
  selected,
  timezone,
  onSelect,
}: {
  row: AuditRow;
  selected: boolean;
  timezone: string | undefined;
  onSelect: (row: AuditRow) => void;
}) {
  return (
    <Tr
      selected={selected}
      onClick={() => onSelect(row)}
      data-quiet-focus
      className="motion-fast transition-colors focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
    >
      <Td className="whitespace-nowrap text-muted">{formatClock(row.at, timezone, true)}</Td>
      <Td className="max-w-0 truncate">{row.actor || null}</Td>
      <Td className="max-w-0 truncate"><ActionName action={row.action} /></Td>
      <Td className="max-w-0 truncate"><AuditTarget target={row.target} /></Td>
      <Td className="max-w-0 truncate font-mono text-xs text-muted">{row.source || null}</Td>
    </Tr>
  );
});

/** Settings → audit log: who changed what, from where. Read only. */
export function AuditSection() {
  const { t } = useTranslation('audit');
  const timezone = useTimezone();
  const [actor, setActor] = useState('');
  const [action, setAction] = useState('');
  const [range, setRange] = useState<AuditRange>('7d');
  const [page, setPage] = useState(1);
  const [open, setOpen] = useState<AuditRow | null>(null);
  const [statsOpen, setStatsOpen] = useState(false);
  // Bumped by "clear", so the filter fields start over with what they show.
  const [cleared, setCleared] = useState(0);
  const log = useAuditLog({ actor, action, range, page });
  const filtered = actor !== '' || action !== '' || range !== 'all';

  const total = log.data?.total ?? 0;
  const statsAvailable = useAuditSummaryAvailable({ actor, action, range, rows: log.data?.items ?? [], total });
  const stale = log.isPlaceholderData;
  // A page past the end (the window moved on) has nothing to show: go to the last page.
  useEffect(() => {
    const last = Math.max(1, Math.ceil(total / auditPageSize));
    if (!stale && page > last) setPage(last);
  }, [stale, total, page]);

  const clear = useCallback(() => { setActor(''); setAction(''); setRange('all'); setPage(1); setCleared(count => count + 1); }, []);
  const applyActor = useCallback((value: string) => { setActor(value); setPage(1); setCleared(count => count + 1); }, []);
  const applyAction = useCallback((value: string) => { setAction(value); setPage(1); setCleared(count => count + 1); }, []);
  const handleSelectRow = useCallback((row: AuditRow) => setOpen(row), []);

  return (
    <div className="flex max-w-[1120px] flex-col gap-4">
      <Panel
        title={<>{t('title')}{log.data && <Count value={total} className="ml-2 font-normal text-dim" />}</>}
        actions={statsAvailable ? (
          <Button
            size="sm"
            variant="ghost"
            aria-expanded={statsOpen}
            onClick={() => setStatsOpen(v => !v)}
          >
            {t(statsOpen ? 'summary.collapse' : 'summary.expand')}
            {statsOpen ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
          </Button>
        ) : undefined}
      >
        <div className="grid grid-cols-2 items-center gap-2 border-b border-line px-[var(--panel-gutter)] py-3 sm:flex sm:flex-wrap">
          <PrefixInput key={`actor-${cleared}`} label={t('filter.actor')} value={actor} onCommit={value => { setActor(value); setPage(1); }} />
          <PrefixInput key={`action-${cleared}`} label={t('filter.action')} value={action} onCommit={value => { setAction(value); setPage(1); }} mono />
          <Select value={range} onValueChange={value => { setRange(value as AuditRange); setPage(1); }}>
            <SelectTrigger aria-label={t('filter.range')} className="col-span-2 sm:w-36"><SelectValue /></SelectTrigger>
            <SelectContent>{auditRanges.map(value => <SelectItem key={value} value={value}>{t(`range.${value}`)}</SelectItem>)}</SelectContent>
          </Select>
        </div>
        {statsOpen && (
          <AuditCharts
            actor={actor}
            action={action}
            range={range}
            rows={log.data?.items ?? []}
            total={total}
            onSelectActor={applyActor}
            onSelectAction={applyAction}
          />
        )}

        {log.isPending && <SkeletonRows rows={8} label={t('loading')} />}
        {log.isError && !log.data && (
          <EmptyState compact tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void log.refetch()}>{t('retry')}</Button>}>{log.error.message}</EmptyState>
        )}
        {log.data && total === 0 && (
          <EmptyState title={filtered ? t('emptyFiltered') : t('empty')} action={filtered ? <Button size="sm" onClick={clear}>{t('clear')}</Button> : undefined} />
        )}
        {log.data && total > 0 && (
          <>
            <TableScroll aria-label={t('title')} className={`motion-base transition-opacity ${stale ? 'opacity-60' : ''}`} aria-busy={stale}>
              <Table className="ui-record-table audit-records min-w-[760px]">
                <THead>
                  <Tr>
                    <Th className="w-[19%]">{t('columns.at')}</Th>
                    <Th className="w-[14%]">{t('columns.actor')}</Th>
                    <Th className="w-[20%]">{t('columns.action')}</Th>
                    <Th>{t('columns.target')}</Th>
                    <Th className="w-[14%]">{t('columns.source')}</Th>
                  </Tr>
                </THead>
                <TBody>
                  {log.data.items.map(row => (
                    <AuditLogRow
                      key={row.id}
                      row={row}
                      selected={open?.id === row.id}
                      timezone={timezone}
                      onSelect={handleSelectRow}
                    />
                  ))}
                </TBody>
              </Table>
            </TableScroll>
            <Pagination page={page} pageSize={auditPageSize} total={total} onPage={setPage} />
          </>
        )}
      </Panel>
      <EntryDrawer entry={open} timezone={timezone} onClose={() => setOpen(null)} />
    </div>
  );
}

/** The name of an audit action ("user.role" → "修改用户角色"); undefined when there is none, so the code itself is shown. */
function useActionName(): (action: string) => string | undefined {
  const { t } = useTranslation('audit');
  return action => t(`actions.${action.replaceAll('.', '_')}`, { defaultValue: '' }) || undefined;
}

/** The action by name, its code on hover (what the filter and support go by); the code alone when it has no name. */
function ActionName({ action }: { action: string }) {
  const name = useActionName()(action);
  if (!name) {
    return (
      <Tooltip content={action}>
        <span tabIndex={0} data-row-tooltip="" className="rounded-sm font-mono text-xs">{action}</span>
      </Tooltip>
    );
  }
  return (
    <Tooltip content={<span className="font-mono">{action}</span>}>
      <span>{name}</span>
    </Tooltip>
  );
}

const targetRoutes: Record<string, (id: string) => string> = {
  page: id => `/reports/${encodeURIComponent(id)}`,
  assistant_conversation: id => `/assistant/${encodeURIComponent(id)}`,
  incident: id => `/incidents/${encodeURIComponent(id)}`,
  topology_node: id => `/topology?node=${encodeURIComponent(id)}`,
  workflow: id => `/workflows/${encodeURIComponent(id)}`,
  device: id => `/devices/hosts/${encodeURIComponent(id)}`,
  inspection_task: id => `/inspections?task=${encodeURIComponent(id)}`,
  kube_cluster: id => `/kube/${encodeURIComponent(id)}/overview`,
  action: id => `/approvals?id=${encodeURIComponent(id)}`,
  approval: id => `/approvals?id=${encodeURIComponent(id)}`,
};

function splitAuditTarget(raw: string): { kind: string; id: string } | null {
  const colon = raw.indexOf(':');
  const slash = raw.indexOf('/');
  const sep = colon >= 0 && slash >= 0 ? Math.min(colon, slash) : Math.max(colon, slash);
  if (sep <= 0 || sep === raw.length - 1) return null;
  return { kind: raw.slice(0, sep), id: raw.slice(sep + 1) };
}

function formatAuditTarget(target: string, t: TFunction<'audit'>): { label: string; href: string | null } | null {
  const parsed = splitAuditTarget(target);
  if (!parsed) return null;
  const kindLabel = t(`targets.${parsed.kind}`, { defaultValue: '' });
  if (!kindLabel) return null;
  const isNumericId = /^\d+$/.test(parsed.id);
  const label = isNumericId ? `${kindLabel} #${parsed.id}` : `${kindLabel}: ${parsed.id}`;
  const route = isNumericId ? targetRoutes[parsed.kind] : undefined;
  return { label, href: route ? route(parsed.id) : null };
}

function AuditTarget({ target, showRaw = false }: { target: string; showRaw?: boolean }) {
  const { t } = useTranslation('audit');
  if (!target) return <span className="text-dim">—</span>;
  const formatted = formatAuditTarget(target, t);
  if (!formatted) {
    return (
      <Tooltip content={target}>
        <span tabIndex={0} data-row-tooltip="" className="rounded-sm font-mono text-xs">{target}</span>
      </Tooltip>
    );
  }
  const node = formatted.href ? (
    <Tooltip content={<span className="font-mono">{target}</span>}>
      <Link
        to={formatted.href}
        onClick={event => event.stopPropagation()}
        className="text-accent-fg hover:underline"
      >
        {formatted.label}
      </Link>
    </Tooltip>
  ) : (
    <Tooltip content={<span className="font-mono">{target}</span>}>
      <span>{formatted.label}</span>
    </Tooltip>
  );
  if (!showRaw) return node;
  return (
    <div className="flex flex-col gap-0.5">
      <div>{node}</div>
      <span className="break-all font-mono text-xs leading-5 text-muted">{target}</span>
    </div>
  );
}

/** A filter typed as a prefix; the query follows 300 ms after the last keystroke (Enter at once). Remount it (by key) to clear it. */
function PrefixInput({ label, value, onCommit, mono }: { label: string; value: string; onCommit: (value: string) => void; mono?: boolean }) {
  const [input, setInput] = useState(value);
  const commit = useRef(onCommit);
  commit.current = onCommit;
  useEffect(() => {
    const next = input.trim();
    if (next === value) return;
    const timer = setTimeout(() => commit.current(next), 300);
    return () => clearTimeout(timer);
  }, [input, value]);
  return (
    <SearchBox
      value={input}
      onChange={setInput}
      label={label}
      placeholder={label}
      className={cx('min-w-0 sm:w-48', mono && '[&_input]:font-mono')}
    />
  );
}

function EntryDrawer({ entry, timezone, onClose }: { entry: AuditRow | null; timezone?: string; onClose: () => void }) {
  const { t } = useTranslation('audit');
  const kept = useKept(entry);
  const detail = Object.entries(kept?.detail ?? {});
  const name = useActionName()(kept?.action ?? '');
  return (
    <Drawer open={!!entry} onClose={onClose} width="w-[min(480px,100vw)]" title={kept ? name ?? <span className="font-mono text-[15px]">{kept.action}</span> : ''}>
      {kept && (
        <div key={kept.id} className="ui-swap flex flex-col gap-5 px-5 py-4">
          <dl className="grid grid-cols-[88px_minmax(0,1fr)] gap-x-4 gap-y-2.5 text-[13px]">
            <dt className="text-muted">{t('columns.at')}</dt><dd className="tabular-nums">{formatClock(kept.at, timezone, true)}</dd>
            <dt className="text-muted">{t('columns.actor')}</dt><dd className="break-words">{kept.actor || '—'}</dd>
            <dt className="text-muted">{t('columns.action')}</dt><dd>{name && <span className="block">{name}</span>}<span className={name ? 'break-all font-mono text-xs leading-5 text-muted' : 'break-all font-mono text-xs leading-5'}>{kept.action}</span></dd>
            <dt className="text-muted">{t('columns.target')}</dt><dd className="break-words"><AuditTarget target={kept.target} showRaw /></dd>
            <dt className="text-muted">{t('columns.source')}</dt><dd className="break-all font-mono text-xs leading-5">{kept.source || '—'}</dd>
          </dl>
          {detail.length > 0 && (
            <section className="flex flex-col gap-2">
              <h3 className="text-xs font-semibold text-dim">{t('detail')}</h3>
              <dl className="grid grid-cols-[minmax(88px,max-content)_minmax(0,1fr)] gap-x-4 gap-y-2 rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5">
                {detail.map(([key, value]) => (
                  <div key={key} className="contents">
                    <dt className="text-dim">{key}</dt>
                    <dd className="whitespace-pre-wrap break-all text-code-fg">{typeof value === 'string' ? value : JSON.stringify(value, null, 2)}</dd>
                  </div>
                ))}
              </dl>
            </section>
          )}
        </div>
      )}
    </Drawer>
  );
}
