import { useQueryClient } from '@tanstack/react-query';
import { Check, Link2Off, Pencil, PlugZap, X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatRecent } from '../../lib/format';
import { useComponents, useTimezone, type ComponentStatus } from '../../lib/session';
import {
  Badge, Button, EmptyState, IconButton, Panel, SkeletonRows, Spinner, StatusPill, Table, TableScroll, TBody, Td, Th, THead, toast, Tooltip, Tr, type Tone,
} from '../../ui';
import { isLogStoreKind, savedDraft, useSources, useTestSource, type Source, type SourceKind, type UnboundSource } from './api';
import { CapabilitiesPanel } from './CapabilitiesPanel';
import { SourceDrawer } from './SourceDrawer';
import { probeText } from './parts';

const statusTone: Record<NonNullable<ComponentStatus['lifecycle']>, Tone> = {
  not_configured: 'neutral', pending: 'neutral', connected: 'ok', error: 'bad', disabled: 'neutral',
};

/** Settings → data sources: where the five observability components are, how to sign in to them, and whether they answer. */
export function DataSourcesSection() {
  const { t } = useTranslation(['datasources', 'home']);
  const sources = useSources();
  const components = useComponents();
  const [editing, setEditing] = useState<Source | null>(null);
  const [rebind, setRebind] = useState<SourceKind | null>(null);
  const [unbound, setUnbound] = useState<UnboundSource[]>([]);
  const pendingBindings = unbound.filter(item => sources.data?.items.some(source => source.kind === item.kind && !source.grafana_uid));
  const byName = new Map(components.data?.map(component => [component.name, component]));

  return (
    <div className="flex max-w-[1120px] flex-col gap-4">
      {pendingBindings.length > 0 && (
        <div role="status" className="ui-reveal flex flex-wrap items-center gap-2 rounded-[10px] border border-warn/40 bg-warn-soft py-2 pl-4 pr-2">
          <Link2Off size={15} aria-hidden className="shrink-0 text-warn" />
          <span className="mr-1 text-[13px] font-medium text-warn">{t('unbind.done', { count: pendingBindings.length })}</span>
          {pendingBindings.map(item => (
            <Button key={item.kind} size="sm" onClick={() => {
              const source = sources.data?.items.find(source => source.kind === item.kind);
              if (source) {
                setRebind(item.kind);
                setEditing(source);
              }
            }}>{t('unbind.rebind', { name: item.name })}</Button>
          ))}
          <span className="flex-1" />
          <IconButton label={t('unbind.dismiss')} onClick={() => setUnbound([])} className="size-7 rounded-md"><X size={14} aria-hidden /></IconButton>
        </div>
      )}
      <Panel title={t('title')}>
        {sources.isPending && <SkeletonRows rows={5} label={t('loading')} />}
        {sources.isError && !sources.data && (
          <EmptyState compact tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void sources.refetch()}>{t('retry')}</Button>}>{sources.error.message}</EmptyState>
        )}
        {sources.data && sources.data.items.length === 0 && <EmptyState compact title={t('empty')} />}
        {sources.data && sources.data.items.length > 0 && (
          <TableScroll aria-label={t('title')}>
            <Table className="settings-sources page-enter min-w-[760px]">
              <THead>
                <Tr>
                  <Th className="w-[24%]">{t('columns.name')}</Th>
                  <Th>{t('columns.url')}</Th>
                  <Th className="w-[12%]">{t('columns.auth')}</Th>
                  <Th className="w-[20%]">{t('columns.status')}</Th>
                  <Th className="w-20"><span className="sr-only">{t('columns.actions')}</span></Th>
                </Tr>
              </THead>
              <TBody>
                {sources.data.items.map(source => (
                  <SourceRow
                    key={source.kind}
                    source={source}
                    status={components.isError ? undefined : byName.get(source.name)}
                    statusLoading={components.isPending}
                    selected={editing?.kind === source.kind}
                    onEdit={() => { setRebind(null); setEditing(source); }}
                  />
                ))}
              </TBody>
            </Table>
          </TableScroll>
        )}
      </Panel>
      <CapabilitiesPanel />
      <SourceDrawer
        source={editing && (sources.data?.items.find(item => item.kind === editing.kind) ?? editing)}
        rebind={editing !== null && editing.kind === rebind}
        onClose={() => setEditing(null)}
        onUnbound={setUnbound}
      />
    </div>
  );
}

function SourceRow({ source, status, statusLoading, selected, onEdit }: { source: Source; status?: ComponentStatus; statusLoading: boolean; selected: boolean; onEdit: () => void }) {
  const { t } = useTranslation(['datasources', 'home']);
  const timezone = useTimezone();
  const client = useQueryClient();
  const test = useTestSource();
  // The icon shows the outcome for a moment after a test, then goes back to the plug.
  const [outcome, setOutcome] = useState<'ok' | 'bad' | null>(null);
  useEffect(() => {
    if (!outcome) return;
    const timer = setTimeout(() => setOutcome(null), 1600);
    return () => clearTimeout(timer);
  }, [outcome]);

  const run = () =>
    test.mutate({ kind: source.kind, ...savedDraft(source) }, {
      onSuccess: result => {
        setOutcome(result.status === 'ok' ? 'ok' : 'bad');
        const desc = isLogStoreKind(source.kind) && result.code
          ? t(`probe.code.${result.code}`, {
              value: result.value ?? 0,
              accessible: result.indices_accessible?.length ?? 0,
              total: result.indices_checked?.length ?? 0,
              defaultValue: result.detail,
            })
          : probeText(t, result);
        toast(result.status === 'ok'
          ? { title: t('test.ok', { name: source.name }), description: desc, tone: 'ok' }
          : { title: t('test.failed', { name: source.name }), description: desc, tone: 'bad' });
        void client.invalidateQueries({ queryKey: ['system-components'] });
      },
      onError: error => { setOutcome('bad'); toast({ title: t('test.failed', { name: source.name }), description: error.message, tone: 'bad' }); },
    });

  const updated = source.origin === 'saved' && source.updated_at
    ? t('origin.savedBy', { who: source.updated_by || '—', when: formatRecent(source.updated_at, timezone) })
    : t('origin.defaultTip');

  return (
    <Tr selected={selected} className="group">
      <Td>
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-semibold">{source.name}</span>
          <Tooltip content={updated}>
            <span tabIndex={0} className="inline-flex">
              <Badge tone={source.origin === 'saved' ? 'accent' : 'neutral'}>{t(`origin.${source.origin}`)}</Badge>
            </span>
          </Tooltip>
          {source.secret_unreadable && (
            <Tooltip content={t('secretUnreadableTip')}>
              <span tabIndex={0} className="inline-flex"><Badge tone="warn">{t('secretUnreadable')}</Badge></span>
            </Tooltip>
          )}
        </div>
        <span className="text-xs text-dim">
          {t(`home:components.role.${source.name}`, {
            defaultValue: isLogStoreKind(source.kind) ? t(`roles.${source.kind}`) : '',
          })}
        </span>
      </Td>
      <Td className="max-w-0">
        {source.grafana_uid
          ? <span className="flex min-w-0 items-center gap-1.5"><Badge tone="accent">Grafana</Badge><Tooltip content={source.grafana_name}><span tabIndex={0} className="truncate rounded-sm">{source.grafana_name}</span></Tooltip></span>
          : source.url
            ? (
                <div className="flex min-w-0 flex-col gap-1">
                  <Tooltip content={source.url}><span tabIndex={0} className="block truncate rounded-sm font-mono text-xs text-code-fg">{source.url}</span></Tooltip>
                  {isLogStoreKind(source.kind) && (source.environment || (source.indices?.length ?? 0) > 0) && (
                    <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-dim">
                      {source.environment && <Badge tone="neutral">{source.environment}</Badge>}
                      {(source.indices?.length ?? 0) > 0 && (
                        <span className="tabular-nums">{t('indicesCount', { count: source.indices!.length })}</span>
                      )}
                    </div>
                  )}
                </div>
              )
            : <span className="text-dim">—</span>}
      </Td>
      <Td className="text-muted"><span className="mr-1 text-xs text-dim sm:hidden">{t('columns.auth')}</span>{source.grafana_uid ? '—' : t(`auth.${source.auth_type}`)}</Td>
      <Td><LiveStatus status={status} loading={statusLoading} /></Td>
      <Td>
        <div className="flex items-center justify-end gap-0.5">
          <IconButton className="max-sm:size-9" label={source.url || source.grafana_uid ? t('test.run') : t('test.needsUrl')} disabled={test.isPending || !(source.url || source.grafana_uid)} onClick={run}>
            <span key={test.isPending ? 'busy' : outcome ?? 'idle'} className="ui-swap grid place-items-center">
              {test.isPending ? <Spinner /> : outcome === 'ok' ? <Check size={15} aria-hidden className="text-ok" /> : outcome === 'bad' ? <X size={15} aria-hidden className="text-bad" /> : <PlugZap size={15} aria-hidden />}
            </span>
          </IconButton>
          <IconButton className="max-sm:size-9" label={t('edit')} onClick={onEdit}><Pencil size={14} aria-hidden /></IconButton>
        </div>
      </Td>
    </Tr>
  );
}

/** The pill from the 15-second status poll. A refetch keeps the last answer on screen, so the cell never blinks. */
function LiveStatus({ status, loading }: { status?: ComponentStatus; loading: boolean }) {
  const { t } = useTranslation(['datasources', 'home']);
  if (!status?.lifecycle) return loading ? <span aria-hidden className="ui-skeleton inline-block h-5 w-14 rounded" /> : <span className="text-dim">—</span>;
  const state = status.lifecycle;
  const ms = state === 'connected' && status.code === 'ready' ? status.value : undefined;
  const pill = <StatusPill tone={statusTone[state]}>{t(`status.${state}`)}</StatusPill>;
  const detail = state === 'pending' ? t('status.pendingTip') : state === 'error' ? probeText(t, status) : undefined;
  return (
    <span key={state} className="ui-swap inline-flex items-center gap-2">
      {detail ? <Tooltip content={detail}><span tabIndex={0} className="inline-flex">{pill}</span></Tooltip> : pill}
      {ms !== undefined && <span className="text-xs tabular-nums text-dim">{t('status.ms', { ms })}</span>}
    </span>
  );
}
