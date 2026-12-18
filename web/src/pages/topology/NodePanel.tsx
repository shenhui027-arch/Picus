import { useQuery, type UseQueryResult } from '@tanstack/react-query';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { Link, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { ArrowLeft, ArrowLeftRight, ArrowRight, ChevronDown, Layers, Network, Plus, ScanSearch, X } from 'lucide-react';
import { useTimezone } from '../../lib/session';
import { Ago, AskAssistant, Badge, Button, buttonClass, ConfirmDialog, EmptyState, IconButton, InfoTip, ScrollFade, Spinner, StatusDot, toast, Tooltip } from '../../ui';
import { useTelemetryConfig } from '../telemetry/common';
import { serviceContext } from '../telemetry/serviceContext';
import { metricsHref, observationWindow, scopedLogsHref, serverCallsQuery, serviceCallsQuery, tracesHref, withSelector } from '../telemetry/links';
import { coverageQuery, deviceSelector, panelsQuery } from '../telemetry/metricsApi';
import { useDeleteNode, useDiscovery, useNodeDetail, usePresenceTimeline, type Impact, type ImpactItem, type NodeDetail, type NodeKind, type Presence, type PresenceChange, type TopoNode } from './api';
import { catalogEntry, useCatalog } from './catalog';
import { ComponentPack } from './ComponentPack';
import { DiscoverySummary } from './DiscoveryStatus';
import { codeText, describeSource, impactSentence, listText, nodeDisplayName, relationLabel, siteTime, subtitleOf, summaryValue, typeName } from './format';
import { goneState, impactStatusClass, layerChip, layerOrder, statusLabelKey, statusTone } from './labels';
import { AddRelationButton, DeleteManualRelation, ManualPin } from './ManualRelation';
import { quietTraffic } from './marks';
import { impactTree, instanceGroups, observationState, peerBranches, type PeerBranch } from './panelGroups';
import { familyFromProcess, looksLikeMainClass, openComponents, openProfiles } from './rules/api';

const section = 'flex flex-col gap-1.5 border-t border-panel-2 pt-3';
const heading = 'flex items-center gap-1 text-[13px] font-semibold leading-5';

/** Goes to a node elsewhere on the canvas: its view and layer opened, filters that hide it let go. */
type Locate = (id: number, hint: { kind: NodeKind }) => void;

function ImpactSection({ impact, onSelect }: { impact: UseQueryResult<Impact>; onSelect: Locate }) {
  const { t } = useTranslation('topology');
  if (impact.isPending) return <p className="text-[13px] text-muted">{t('panel.impactLoading')}</p>;
  if (!impact.data) {
    return (
      <div role="alert" className="flex flex-col items-start gap-2">
        <p className="text-[13px] text-bad">{t('panel.impactFailed', { message: impact.error?.message ?? '' })}</p>
        <Button size="sm" onClick={() => void impact.refetch()}>{t('state.retry')}</Button>
      </div>
    );
  }
  const items = impact.data.items ?? [];
  const omitted = Object.values(impact.data.omitted ?? {}).reduce((sum, count) => sum + (count ?? 0), 0);
  const { groups, children } = impactTree(items);
  return (
    <>
      <p className="text-[13px] text-muted">{impactSentence(impact.data)}</p>
      {groups.length > 0 && (
        <ul className="divide-y divide-line/60">
          {groups.map(([key, group]) => {
            const first = group[0];
            const resources = children.get(first.node.id);
            return (
              <li key={key}>
                {group.length > 1 ? (
                  <Instances subtype={first.node.subtype!} count={group.length}>
                    {group.map(item => <li key={item.node.id}><ImpactRow item={item} onSelect={onSelect} /></li>)}
                  </Instances>
                ) : (
                  <>
                    <ImpactRow item={first} onSelect={onSelect} />
                    {resources && (
                      <details className="topo-resources">
                        <summary>
                          {(['container', 'process'] as const).map(kind => {
                            const count = resources.filter(item => item.node.kind === kind).length;
                            return count > 0 && <span key={kind}>{t(`impactCount.${kind}`, { count })}</span>;
                          })}
                          <ChevronDown size={13} aria-hidden />
                        </summary>
                        <ul>{resources.map(item => <li key={item.node.id}><ImpactRow item={item} onSelect={onSelect} /></li>)}</ul>
                      </details>
                    )}
                  </>
                )}
              </li>
            );
          })}
        </ul>
      )}
      {omitted > 0 && <p className="text-xs text-dim">{t('panel.more', { count: omitted })}</p>}
    </>
  );
}

function ImpactRow({ item, onSelect }: { item: ImpactItem; onSelect: Locate }) {
  const { t } = useTranslation('topology');
  const { node } = item;
  const previous = item.path_names.at(-2);
  const via = item.hops > 1 && previous ? t('panel.via', { name: previous })
    : t(item.via === 'connects' ? 'panel.directLink' : item.via === 'runs_on' ? 'panel.directRunsOn' : 'panel.direct');
  return (
    <Tooltip content={item.path_names.join(' → ') || nodeDisplayName(node)}>
      <button type="button" onClick={() => onSelect(node.id, { kind: node.kind })}
        className="block w-full rounded py-1.5 text-left text-xs leading-5 hover:bg-panel-2">
        <span className="flex items-baseline justify-between gap-2">
          <span className="font-medium [overflow-wrap:anywhere]">{nodeDisplayName(node)}</span>
          <span className="shrink-0 text-dim">{t(`kind.${node.kind}`)}</span>
        </span>
        <span className="flex flex-wrap items-center gap-x-1.5 text-[11px]">
          <StatusDot tone={statusTone[node.status]} size="xs" />
          <span className={impactStatusClass[node.status]}>{t(`impactStatus.${node.status}`)}</span>
          {item.redundant && <span className="text-muted">{t('panel.redundant')}</span>}
          {item.stale && <span className="text-warn">{t('panel.viaStale')}</span>}
          <span className="text-dim [overflow-wrap:anywhere]">{via}</span>
        </span>
      </button>
    </Tooltip>
  );
}

function Instances({ subtype, count, children }: { subtype: string; count: number; children: ReactNode }) {
  const { t } = useTranslation('topology');
  return (
    <details className="topo-instances">
      <summary>
        <Layers size={14} className="shrink-0 text-accent-fg" aria-hidden />
        <span className="flex-1 font-medium text-fg [overflow-wrap:anywhere]">{typeName('middleware', subtype)}</span>
        <span className="shrink-0 tabular-nums">{t('edit.instances', { count })}</span>
        <ChevronDown size={13} aria-hidden />
      </summary>
      <ul>{children}</ul>
    </details>
  );
}

function CollectionEvidence({ detail }: { detail: NodeDetail }) {
  const { t } = useTranslation('topology');
  const timezone = useTimezone();
  const check = detail.auto_checks?.find(item => item.id === 'prometheus_scrape');
  const routes = new Map<string, Set<string>>();
  for (const relation of detail.relations ?? []) {
    for (const { endpoint, signal } of relation.otlp_targets ?? []) {
      const signals = routes.get(endpoint) ?? new Set<string>();
      signals.add(t(`collection.${signal}`));
      routes.set(endpoint, signals);
    }
  }
  if (!check && !routes.size) return null;
  const lastSpan = detail.node.attrs?.last_span_at;
  return (
    <div className={section}>
      {check && (
        <>
          <h3 className={heading}>{t('collection.scrape')}<InfoTip side="left">{t('collection.scrapeHelp')}</InfoTip></h3>
          <p className="flex flex-wrap items-center gap-1.5 text-[13px] text-muted">
            <StatusDot size="xs" tone={check.state === 'up' ? 'ok' : check.state === 'down' ? 'bad' : 'neutral'} />
            {t(`collection.${check.reason ?? check.state}`)}
            {check.observed_at && <Ago at={check.observed_at} timezone={timezone} className="ml-auto text-xs tabular-nums" />}
          </p>
        </>
      )}
      {routes.size > 0 && (
        <>
          <h3 className={heading}>{t('collection.routes')}<InfoTip side="left">{t('collection.routesHelp')}</InfoTip></h3>
          <dl className="flex flex-col gap-2 text-xs leading-5">
            {[...routes].map(([endpoint, signals]) => (
              <div key={endpoint}>
                <dt className="text-muted">{[...signals].join(t('list.clauses'))}</dt>
                <dd className="font-mono [overflow-wrap:anywhere]">{endpoint}</dd>
              </div>
            ))}
          </dl>
          <p className="text-xs leading-5 text-muted">
            {typeof lastSpan === 'string' && lastSpan
              ? <>{t('collection.traceSeen')} <Ago at={lastSpan} timezone={timezone} /></>
              : t('collection.noTrace')}
          </p>
        </>
      )}
    </div>
  );
}

function Relations({ detail, onSelect, canOperate }: { detail: NodeDetail; onSelect: Locate; canOperate: boolean }) {
  const { t } = useTranslation('topology');
  const relations = detail.relations ?? [];
  if (relations.length === 0) return <p className="text-[13px] text-muted">{t('panel.noRelations')}</p>;
  const groups = instanceGroups(peerBranches(relations));
  return (
    <div className="topo-neighbors">
      <div className="flex w-fit max-w-full items-center gap-2 rounded-md border border-accent/40 bg-accent/10 px-2.5 py-1.5 text-xs font-semibold">
        <Network size={14} className="shrink-0 text-accent-fg" aria-hidden />
        <span className="font-medium [overflow-wrap:anywhere]">{nodeDisplayName(detail.node)}</span>
      </div>
      <ul>
        {groups.map(([key, group]) => {
          const rows = group.map(branch => (
            <PeerRow key={branch.node.id} branch={branch} detail={detail} onSelect={onSelect} canOperate={canOperate} />
          ));
          if (group.length === 1) return rows;
          return (
            <li key={key} className="topo-branch-group">
              <Instances subtype={group[0].node.subtype!} count={group.length}>{rows}</Instances>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function PeerRow({ branch, detail, onSelect, canOperate }: { branch: PeerBranch; detail: NodeDetail; onSelect: Locate; canOperate: boolean }) {
  const { t } = useTranslation('topology');
  const timezone = useTimezone();
  const [expanded, setExpanded] = useState(false);
  const { node: peer, edges } = branch;
  const name = nodeDisplayName(peer);
  const Arrow = edges.some(edge => edge.direction !== edges[0].direction) ? ArrowLeftRight
    : edges[0].direction === 'in' ? ArrowLeft : ArrowRight;
  const labels = [...new Set(edges.map(edge => edge.relation))];
  return (
    <li className="topo-branch">
      <Arrow size={17} aria-hidden className="absolute left-0 top-2 text-accent-fg" />
      <button type="button" className="min-w-0 text-left text-xs font-medium leading-5 [overflow-wrap:anywhere] hover:text-accent-fg hover:underline"
        title={name} onClick={() => onSelect(peer.id, { kind: peer.kind })}>{name}</button>
      <button type="button" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}
        className="ml-auto flex max-w-full flex-wrap items-center justify-end gap-1 rounded py-1 text-[11px] text-muted hover:text-fg">
        <span className="sr-only left-0">{name} · {t('panel.relations')}</span>
        {labels.map(label => {
          const group = edges.filter(edge => edge.relation === label);
          const states = [...new Set(group.map(observationState))];
          const titles = [...new Set(group.map(edge => relationLabel(label, edge.direction)))];
          const tooltip = [...new Set(group.map(edge =>
            relationLabel(label, edge.direction) + ' · ' + t(`presence.state.${observationState(edge)}`),
          ))].join(t('list.clauses'));
          return (
            <Tooltip key={label} content={tooltip}>
              <span className="flex items-center gap-1 rounded bg-panel-2 px-1.5 leading-5">
                {states.map(state => <StatusDot key={state} tone={changeTone[state]} size="xs" />)}
                <span aria-hidden>{label === 'talks_to' ? 'TCP' : titles.join(' / ')}</span>
                <span className="sr-only left-0">{tooltip}</span>
              </span>
            </Tooltip>
          );
        })}
        <ChevronDown size={13} aria-hidden className={expanded ? 'rotate-180' : ''} />
      </button>
      {expanded && (
        <div className="w-full">
          {edges.map(relation => {
            const { direction } = relation;
            const ports = [relation.from_port, relation.to_port].filter(Boolean).join(' → ');
            const sources = relation.sources ?? [];
            const traffic = quietTraffic(relation);
            const manualIds = relation.manual_ids ?? [];
            const [from, to] = direction === 'out' ? [nodeDisplayName(detail.node), name] : [name, nodeDisplayName(detail.node)];
            return (
              <div key={`${direction}-${relation.relation}-${(relation.edge_ids ?? []).join(',')}-${ports}`} className="mb-1.5 rounded-md bg-panel px-2.5 py-2 text-xs leading-5 [overflow-wrap:anywhere]">
                <div className="flex flex-wrap items-center gap-1.5">
                  {direction === 'in' ? <ArrowLeft size={13} aria-hidden /> : <ArrowRight size={13} aria-hidden />}
                  {relationLabel(relation.relation, direction)}
                  {relation.manual && <ManualPin />}
                  <span className={relationTone(relation)}>{t(`presence.state.${observationState(relation)}`)}</span>
                  {manualIds.length > 0 && <DeleteManualRelation ids={manualIds} from={from} to={to} relation={relation.relation} canOperate={canOperate} />}
                </div>
                {ports && <div className="font-mono text-dim">{ports}</div>}
                <div className={relationTone(relation)}>
                  {relationWhy(relation.presence, t)}
                  {sources.length ? sources.map(source => describeSource(source, detail.now)).join(t('list.clauses')) : t(relation.manual ? 'source.manual' : 'source.unknown')}
                </div>
                {traffic && <div className="text-dim">{t('traffic.last')}<Ago at={traffic} timezone={timezone} className="tabular-nums text-muted" /></div>}
              </div>
            );
          })}
        </div>
      )}
    </li>
  );
}

/** Deleting asks first, in a dialog that says what goes with the node and what may come back. */
function DeleteNode({ id, name, onDeleted }: { id: number; name: string; onDeleted: () => void }) {
  const { t } = useTranslation('topology');
  const remove = useDeleteNode();
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button variant="danger" onClick={() => setOpen(true)}>{t('panel.delete')}</Button>
      <ConfirmDialog
        open={open}
        onOpenChange={next => { if (!remove.isPending) setOpen(next); }}
        title={t('panel.deleteTitle', { name })}
        confirm={t('panel.confirmDelete')}
        pending={remove.isPending}
        onConfirm={() => remove.mutate(id, {
          onSuccess: () => { setOpen(false); onDeleted(); },
          onError: error => toast({ title: error.message, tone: 'bad' }),
        })}
      >
        {t('panel.deleteConfirm')}
      </ConfirmDialog>
    </>
  );
}

type PortAttr = { protocol?: string; host_port?: number; container_port?: number };

/** What the runtime said about a container; a fact it did not report is a dash. */
function ContainerFacts({ attrs }: { attrs: Record<string, unknown> }) {
  const { t } = useTranslation('topology');
  const timezone = useTimezone();
  const text = (key: string) => (typeof attrs[key] === 'string' ? (attrs[key] as string) : '');
  const ports = Array.isArray(attrs.ports)
    ? (attrs.ports as PortAttr[]).map(port => `${port.host_port ? `${port.host_port}→` : ''}${port.container_port}/${port.protocol}`).join(', ')
    : '';
  const namespace = text('namespace');
  const pod = text('pod');
  const started = text('started_at');
  const facts: [string, string][] = [
    [t('container.image'), text('image')],
    [t('container.state'), text('state') ? codeText('containerState', text('state')) : ''],
    [t('container.runtime'), text('runtime')],
    [t('container.pod'), pod ? (namespace ? `${namespace}/${pod}` : pod) : ''],
    [t('container.ports'), ports],
    [t('container.startedAt'), started ? siteTime(started, timezone) : ''],
  ];
  return (
    <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1 text-[13px] leading-5">
      {facts.map(([label, value]) => (
        <div key={label} className="contents">
          <dt className="text-muted">{label}</dt>
          <dd className={`break-all ${value ? 'font-mono text-xs leading-5' : 'text-dim'}`}>{value || t('list.dash')}</dd>
        </div>
      ))}
    </dl>
  );
}

const numbers = (value: unknown): number[] => (Array.isArray(value) ? value.filter((v): v is number => typeof v === 'number') : []);

/** A middleware instance's own ports, each with what it serves when the catalog knows, and what recognized it. */
function InstanceFacts({ attrs, subtype }: { attrs: Record<string, unknown>; subtype: string }) {
  const { t } = useTranslation(['topology', 'topoRules']);
  const own = numbers(attrs.container_ports);
  const ports = own.length > 0 ? own : numbers(attrs.listen_ports);
  const uses = attrs.port_uses && typeof attrs.port_uses === 'object' ? (attrs.port_uses as Record<string, unknown>) : {};
  const identity = typeof attrs.identity === 'string' ? attrs.identity : '';
  if (ports.length === 0 && !identity) return null;
  const family = catalogEntry(subtype)?.family.family ?? subtype;
  const process = typeof attrs.process === 'string' ? attrs.process : '';
  const image = typeof attrs.image === 'string' ? attrs.image : '';
  // Discovery reports a JVM by its main class or jar in place of the process name.
  const why = () => openComponents({
    family,
    probe: { ...(looksLikeMainClass(process) ? { main_class: process } : { process }), image, ports: own.length > 0 ? own : ports },
  });
  const facts: [string, string][] = [
    [t('instance.ports'), ports.map(port => (typeof uses[port] === 'string' ? `${port} ${uses[port] as string}` : String(port))).join(' · ')],
    [t('instance.identity'), identity ? codeText('identity', identity) : ''],
  ];
  return (
    <div className={section}>
      <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1 text-[13px] leading-5">
        {facts.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-muted">{label}</dt>
            <dd className={`break-all ${value ? 'font-mono text-xs leading-5' : 'text-dim'}`}>{value || t('list.dash')}</dd>
          </div>
        ))}
      </dl>
      <button type="button" onClick={why} className="motion-fast inline-flex items-center gap-1 self-start rounded text-xs text-accent-fg transition-colors hover:underline">
        <ScanSearch size={13} aria-hidden />{t('topoRules:node.why')}
      </button>
    </div>
  );
}

type UnrecognizedAttr = { process?: string; ports?: number[]; container?: string; image?: string };

/** Long-running listeners on a host that no component definition recognizes: candidates for catalog.d. */
function UnrecognizedListeners({ attrs, canOperate }: { attrs: Record<string, unknown>; canOperate: boolean }) {
  const { t } = useTranslation(['topology', 'topoRules']);
  // A rule for it, prefilled from what the socket said: its name, ports, and image when in a container.
  const create = (l: UnrecognizedAttr) => {
    const process = l.process ?? '';
    const javaMain = looksLikeMainClass(process);
    const ports = numbers(l.ports);
    openComponents({
      create: {
        family: familyFromProcess(process), display: '',
        match: javaMain ? { main_class: [process] } : { process: [process] },
        ports: ports.map(port => ({ port, use: '' })),
      },
      probe: { ...(javaMain ? { main_class: process } : { process }), image: l.image ?? '', ports },
    });
  };
  const list = Array.isArray(attrs.unrecognized_listeners) ? (attrs.unrecognized_listeners as UnrecognizedAttr[]) : [];
  const dropped = typeof attrs.unrecognized_dropped === 'number' ? attrs.unrecognized_dropped : 0;
  if (list.length === 0) return null;
  return (
    <div className={section}>
      <h3 className={heading}>{t('unrecognized.title')}<span className="font-normal tabular-nums text-muted">{list.length + dropped}</span></h3>
      <ul className="flex flex-col gap-0.5 text-[13px] leading-5">
        {list.map(l => {
          const portsText = numbers(l.ports).join(' · ');
          return (
            <li key={`${l.container ?? ''}/${l.process ?? ''}/${(l.ports ?? []).join(',')}`} className="group flex min-w-0 items-baseline gap-2">
              <span className="flex min-w-0 flex-1 items-baseline gap-1.5 overflow-hidden">
                <Tooltip content={l.process ?? ''} disabled={!l.process}>
                  <span className="min-w-0 truncate font-mono text-xs">{l.process}</span>
                </Tooltip>
                {portsText && (
                  <Tooltip content={portsText}>
                    <span className="min-w-0 max-w-[110px] shrink-0 truncate font-mono text-xs tabular-nums text-muted">{portsText}</span>
                  </Tooltip>
                )}
                {l.container && (
                  <Tooltip content={l.container}>
                    <span className="min-w-0 truncate text-xs text-dim">{l.container.slice(0, 12)}</span>
                  </Tooltip>
                )}
              </span>
              {canOperate && (
                <button type="button" onClick={() => create(l)} aria-label={t('topoRules:node.createFor', { process: l.process })}
                  className="motion-fast inline-flex shrink-0 items-center gap-0.5 rounded px-1 text-xs text-accent-fg opacity-70 transition-opacity hover:opacity-100 focus-visible:opacity-100 group-hover:opacity-100">
                  <Plus size={12} aria-hidden />{t('topoRules:node.createShort')}
                </button>
              )}
            </li>
          );
        })}
      </ul>
      {dropped > 0 && <p className="text-xs text-muted">{t('unrecognized.more', { count: dropped })}</p>}
    </div>
  );
}

/** A machine's CPU on the metrics page, the way its host panel draws it; '' when the metrics source cannot show this machine. */
function useHostCpuQuery(deviceId: number | undefined): string {
  const enabled = deviceId !== undefined;
  const coverage = useQuery({ ...coverageQuery, enabled });
  const target = coverage.data && deviceId !== undefined ? deviceSelector(coverage.data, deviceId, 'host') : undefined;
  const panels = useQuery({ ...panelsQuery('host', target && 'sel' in target ? target.schema : undefined), enabled });
  const cpu = panels.data?.items.find(panel => panel.id === 'cpu');
  return cpu && target && 'sel' in target ? withSelector(cpu.query, target.sel) : '';
}

function Detail({ detail, impact, canOperate, candidates, onSelect, onLocate, onScopeHost, scopedHost, focusHops, onFocusHops }: { detail: NodeDetail; impact: UseQueryResult<Impact>; canOperate: boolean; candidates: TopoNode[]; onSelect: (id: number | null) => void; onLocate: Locate; onScopeHost?: (id: number | null) => void; scopedHost: number | null; focusHops?: number | null; onFocusHops?: (hops: number | null) => void }) {
  const { t } = useTranslation('topology');
  const { node } = detail;
  useCatalog(); // the type chip reads as the catalog says once it has arrived
  const subject = { kind: 'topology_node' as const, id: String(node.id), name: node.name };
  usePageSubject(subject);
  const hostCpu = useHostCpuQuery(detail.links.device_id);
  const traceMetrics = useTelemetryConfig().data?.trace_metrics;
  const [params] = useSearchParams();
  const context = serviceContext(params).toString();
  const search = context ? `?${context}` : '';
  const { interval, seconds } = observationWindow(params);
  const address = typeof node.attrs?.address === 'string' ? node.attrs.address : '';
  // An instance a container publishes on the host says which container it runs in.
  const containerId = typeof node.attrs?.container_id === 'string' ? node.attrs.container_id : '';
  const container = typeof node.attrs?.container_name === 'string' ? node.attrs.container_name : containerId.slice(0, 12);
  // The SNMP vendor profile that classified a device: what a catalog.d override would extend.
  const profile = typeof node.attrs?.snmp_profile === 'string' ? node.attrs.snmp_profile : '';
  const line = [subtitleOf(node), node.owner ? t('panel.ownedBy', { name: node.owner.name }) : '', container ? t('panel.inContainer', { name: container }) : '', address].filter(Boolean).join(' · ');
  // The profile that classified a device opens in its editor, with this device's system group to try.
  const openProfile = () => openProfiles({ profile, probe: { sys_object_id: attr('sys_object_id'), sys_descr: attr('description') } });
  const summary = detail.summary ?? [];
  const deletable = canOperate && (node.manual || node.stale || node.discovered);
  const desired = typeof node.attrs?.desired === 'number' ? node.attrs.desired : null;
  const attr = (key: string) => (typeof node.attrs?.[key] === 'string' ? (node.attrs[key] as string) : '');
  const description = attr('description');
  const cluster = detail.links.kube_cluster_id;
  const kubeLink = cluster === undefined ? ''
    : node.kind === 'workload' ? `/kube/${cluster}/workloads?${new URLSearchParams({ namespace: node.namespace ?? '', q: node.name })}`
      : node.kind === 'cluster' ? `/kube/${cluster}/overview` : '';
  // The metrics behind the node, where there are any: a service's calls, a machine's CPU, the requests into a server.
  const identity = { namespace: attr('namespace'), environment: attr('environment') };
  const metrics = detail.links.service
    ? (traceMetrics ? serviceCallsQuery(traceMetrics, detail.links.service, identity.namespace, identity.environment) : '')
    : detail.links.device_id !== undefined
      ? hostCpu
      : (node.kind === 'middleware' || node.kind === 'external') && (node.sources ?? []).includes('traces')
        ? (traceMetrics ? serverCallsQuery(traceMetrics, node.name) : '')
        : '';
  const middlewarePage = node.kind === 'middleware' ? `/devices/middleware/${node.id}` : '';
  return (
    <>
      <div className="flex flex-col gap-1">
        <span className="flex flex-wrap items-center gap-1.5 text-xs leading-5">
          <span className={`rounded px-1.5 font-semibold ${layerChip[node.layer]}`}>{typeName(node.kind, node.subtype)}</span>
          {/* Health is of when it was last seen: shown only while it still is. */}
          {(!node.presence || node.presence.state === 'online' || node.presence.state === 'unknown') && <Badge tone={statusTone[node.status]}>{t(statusLabelKey(node))}</Badge>}
          {node.presence && node.presence.state !== 'online'
            ? <Badge tone={node.presence.state === 'disconnected' ? 'warn' : 'neutral'}>{t(`presence.state.${node.presence.state}`)}</Badge>
            : node.presence?.new ? <Badge tone="info">{t('presence.badge.new')}</Badge> : node.stale && <Badge tone="warn">{t('panel.stale')}</Badge>}
          {node.discovered && <span className="inline-flex items-center"><Badge tone="info">{t('node.unmanagedBadge')}</Badge><InfoTip>{t('help.unmanaged')}</InfoTip></span>}
          {node.manual && <Badge>{t('panel.manual')}</Badge>}
        </span>
        <div className="flex items-start gap-2">
          <h2 className="min-w-0 flex-1 break-all font-mono text-base font-semibold leading-6">{nodeDisplayName(node)}</h2>
          <AskAssistant subject={subject} />
        </div>
        <p className="text-[13px] leading-5 text-muted">
          {line}
          {profile && (
            <>
              {line && ' · '}
              <button type="button" onClick={openProfile} className="motion-fast rounded text-accent-fg transition-colors hover:underline">{t('panel.snmpProfile', { name: profile })}</button>
            </>
          )}
        </p>
        {node.kind === 'host' && onScopeHost && (
          <span>
            <Button size="sm" onClick={() => onScopeHost(scopedHost === node.id ? null : node.id)}>{t(scopedHost === node.id ? 'host.all' : 'host.only')}</Button>
          </span>
        )}
        {onFocusHops && (
          <div className="mt-1 flex flex-wrap items-center gap-1.5">
            <Button size="sm" variant={focusHops === 1 ? 'primary' : 'secondary'} onClick={() => onFocusHops(focusHops === 1 ? null : 1)}>
              {t('focus.hop1')}
            </Button>
            <Button size="sm" variant={focusHops === 2 ? 'primary' : 'secondary'} onClick={() => onFocusHops(focusHops === 2 ? null : 2)}>
              {t('focus.hop2')}
            </Button>
            {focusHops != null && (
              <Button size="sm" variant="ghost" onClick={() => onFocusHops(null)}>
                {t('focus.clear')}
              </Button>
            )}
          </div>
        )}
        {description && <p className="whitespace-pre-line break-words text-[13px] leading-5 text-muted">{description}</p>}
        {node.presence && node.presence.state !== 'online' && <PresenceLine node={node} />}
      </div>

      {summary.length > 0 && (
        <dl className="grid auto-cols-fr grid-flow-col gap-2">
          {summary.slice(0, 3).map(item => {
            const card = item.tone === 'bad' ? 'border-bad-line bg-bad-soft' : item.tone === 'warn' ? 'border-warn/40 bg-warn-soft' : 'border-line bg-panel';
            const labelColor = item.tone === 'bad' ? 'text-bad-text' : item.tone === 'warn' ? 'text-warn' : 'text-muted';
            const value = item.key === 'ready' && item.value !== null && desired !== null ? `${summaryValue(item)}/${desired}` : summaryValue(item);
            return (
              <div key={item.key} className={`min-w-0 rounded-lg border px-2.5 py-2 ${card}`}>
                <dt className={`truncate text-[11px] leading-4 ${labelColor}`}>{codeText('summary', item.key)}</dt>
                <Tooltip content={item.value === null ? t('summary.missing') : value}>
                  <dd className={`truncate text-sm font-semibold leading-6 tabular-nums ${item.value === null ? 'text-dim' : ''}`}>{value}</dd>
                </Tooltip>
              </div>
            );
          })}
        </dl>
      )}

      <CollectionEvidence detail={detail} />
      {node.kind === 'container' && node.attrs && (
        <div className={section}>
          <ContainerFacts attrs={node.attrs} />
        </div>
      )}

      {node.kind === 'middleware' && node.attrs && <InstanceFacts attrs={node.attrs} subtype={node.subtype ?? ''} />}
      {node.kind === 'middleware' && node.subtype && <ComponentPack subtype={node.subtype} labels={detail.links.metric_labels} ambiguous={detail.links.metric_labels_ambiguous} subject={subject} />}

      {node.kind === 'host' && node.attrs && <UnrecognizedListeners attrs={node.attrs} canOperate={canOperate} />}

      <div className={section}>
        <h3 className={heading}>{t('panel.impact')}<InfoTip side="left">{t('help.impact')}</InfoTip></h3>
        <ImpactSection key={node.id} impact={impact} onSelect={onLocate} />
      </div>

      <div className={section}>
        <h3 className={heading}>
          {t('panel.relations')}<InfoTip side="left">{t('help.relations')}</InfoTip>
          <AddRelationButton key={node.id} node={node} nodes={candidates} canOperate={canOperate} />
        </h3>
        <Relations key={node.id} detail={detail} onSelect={onLocate} canOperate={canOperate} />
      </div>

      <Timeline id={node.id} />

      {(detail.links.device_id !== undefined || detail.links.service || metrics || middlewarePage || kubeLink || deletable) && (
        <div className="mt-auto flex flex-wrap gap-2 pt-1">
          {detail.links.device_id !== undefined && <Link to={`/devices/hosts/${detail.links.device_id}${search}`} className={buttonClass()}>{t('panel.deviceDetail')}</Link>}
          {middlewarePage && <Link to={middlewarePage} className={buttonClass()}>{t('panel.middlewareDetail')}</Link>}
          {node.kind === 'service' && <Link to={`/services/${node.id}${search}`} className={buttonClass()}>{t('panel.serviceDetail')}</Link>}
          {metrics && <Link to={metricsHref(metrics, seconds, detail.links.service ? { service: detail.links.service, ...identity, ...interval } : interval)} className={buttonClass()}>{t('panel.metrics')}</Link>}
          {detail.links.service && <Link to={scopedLogsHref({ service: detail.links.service, ...identity, ...interval }, seconds)} className={buttonClass()}>{t('panel.serviceLogs')}</Link>}
          {detail.links.service && <Link to={tracesHref(detail.links.service, seconds, { ...identity, ...interval, serviceScope: true })} className={buttonClass()}>{t('panel.serviceTraces')}</Link>}
          {kubeLink && <Link to={kubeLink} className={buttonClass()}>{t('panel.kubeWorkload')}</Link>}
          {deletable && <DeleteNode key={node.id} id={node.id} name={nodeDisplayName(node)} onDeleted={() => onSelect(null)} />}
        </div>
      )}
    </>
  );
}

/** The nodes picked with a Shift-drag box, grouped by layer; picking one opens its detail. */
function Selection({ nodes, onSelect, onClear }: { nodes: TopoNode[]; onSelect: (id: number) => void; onClear: () => void }) {
  const { t } = useTranslation('topology');
  return (
    <>
      <div className="flex items-center gap-2">
        <h2 className="flex-1 text-sm font-semibold">{t('panel.selectedCount', { count: nodes.length })}</h2>
        <Button size="sm" onClick={onClear}>{t('panel.clearSelection')}</Button>
      </div>
      {layerOrder.map(layer => {
        const members = nodes.filter(node => node.layer === layer);
        if (members.length === 0) return null;
        return (
          <div key={layer} className={section}>
            <h3 className={heading}>{t(`layer.${layer}`)} <span className="font-normal text-dim">{members.length}</span></h3>
            <ul className="text-[13px] leading-5">
              {members.map(node => (
                <li key={node.id} className="flex justify-between gap-2 py-1">
                  <button type="button" onClick={() => onSelect(node.id)} className="min-w-0 truncate text-left font-mono text-xs text-fg hover:underline">{nodeDisplayName(node)}</button>
                  {goneState(node.presence?.state)
                    ? <span className="shrink-0 text-xs text-dim">{t(`presence.state.${node.presence.state}`)}</span>
                    : <span className={`shrink-0 text-xs ${impactStatusClass[node.status]}`}>{t(statusLabelKey(node))}</span>}
                </li>
              ))}
            </ul>
          </div>
        );
      })}
    </>
  );
}

/** How discovery is doing (behind the page's "last scan" line). */
export function DiscoveryOverview({ isAdmin }: { isAdmin: boolean }) {
  const { t } = useTranslation(['topology', 'telemetry']);
  const discovery = useDiscovery();
  const timezone = useTimezone();
  return (
    <div className="flex flex-col gap-2">
      <h3 className={heading}>
        <span className="flex-1">{t('panel.discovery')}</span>
        {isAdmin && <Link to="/settings/discovery" className="text-xs font-normal text-accent-fg hover:underline">{t('panel.configure')}</Link>}
      </h3>
      {discovery.isPending && <p className="text-[13px] text-muted">{t('panel.discoveryLoading')}</p>}
      {discovery.isError && (
        <div role="alert" className="flex flex-col items-start gap-2">
          <p className="text-[13px] text-bad">{t('panel.discoveryFailed', { message: discovery.error.message })}</p>
          <Button size="sm" onClick={() => void discovery.refetch()}>{t('state.retry')}</Button>
        </div>
      )}
      {discovery.data && <DiscoverySummary discovery={discovery.data} timezone={timezone} />}
    </div>
  );
}

interface PanelProps {
  selectedId: number | null;
  impact: UseQueryResult<Impact>;
  /** The Shift-drag selection; shown when no single node is selected. */
  boxSelected: TopoNode[];
  onClearBox: () => void;
  canOperate: boolean;
  /** What a hand-made relation can point at: the nodes of the graph. */
  candidates: TopoNode[];
  onSelect: (id: number | null) => void;
  onLocate: Locate;
  /** The layered view: look at one machine alone (null: all again). */
  onScopeHost?: (id: number | null) => void;
  scopedHost?: number | null;
  focusHops?: number | null;
  onFocusHops?: (hops: number | null) => void;
}

/**
 * The detail panel: the selected node or a box selection. With neither it is out of the way; on a
 * wide screen it slides in over the canvas's right edge (the canvas keeps its width, so nothing
 * is laid out again), on a narrow one it sits below the canvas.
 */
export function NodePanel({ selectedId, impact, boxSelected, onClearBox, canOperate, candidates, onSelect, onLocate, onScopeHost, scopedHost = null, focusHops, onFocusHops }: PanelProps) {
  const { t } = useTranslation('topology');
  // While the panel slides out, it keeps showing what it showed.
  const [leaving, setLeaving] = useState<{ id: number | null; box: TopoNode[] } | null>(null);
  const last = useRef<{ id: number | null; box: TopoNode[] }>({ id: selectedId, box: boxSelected });
  const open = selectedId !== null || boxSelected.length > 0;
  useEffect(() => {
    if (open) {
      last.current = { id: selectedId, box: boxSelected };
      setLeaving(null);
      return;
    }
    if (last.current.id === null && last.current.box.length === 0) return;
    setLeaving(last.current);
    last.current = { id: null, box: [] };
    const timer = window.setTimeout(() => setLeaving(null), 260);
    return () => window.clearTimeout(timer);
  }, [open, selectedId, boxSelected]);
  const shownId = open ? selectedId : (leaving?.id ?? null);
  const shownBox = open ? boxSelected : (leaving?.box ?? []);
  const detail = useNodeDetail(shownId);
  // The content fades in whenever the panel switches between a node and a box selection.
  const mode = shownId !== null ? `node-${shownId}-${detail.data ? 'ready' : 'waiting'}` : 'box';
  const close = () => (selectedId !== null ? onSelect(null) : onClearBox());
  return (
    <aside
      aria-label={t('panel.label')}
      aria-hidden={!open}
      className={`topo-panel w-full shrink-0 border-t border-panel-2 bg-sidebar lg:absolute lg:inset-y-0 lg:right-0 lg:z-30 lg:flex lg:w-[340px] lg:flex-col lg:overflow-hidden lg:border-l lg:border-t-0 ${open ? 'topo-panel-open' : 'max-lg:hidden'}`}
    >
      {(shownId !== null || shownBox.length > 0) && (
        <IconButton size="sm" label={t('panel.deselect')} onClick={close} className="absolute right-3 top-3 z-10">
          <X size={15} aria-hidden />
        </IconButton>
      )}
      <ScrollFade surface="sidebar">
        <div key={mode} className="topo-fade-in flex min-h-full flex-col gap-3.5 px-5 py-4">
          {shownId === null && shownBox.length > 0 && <Selection nodes={shownBox} onSelect={onSelect} onClear={onClearBox} />}
          {shownId !== null && detail.isPending && <EmptyState icon={<Spinner size={20} />} title={t('panel.loading')} />}
          {shownId !== null && detail.isError && !detail.data && (detail.error instanceof ApiError && detail.error.status === 404 ? (
            <EmptyState title={t('panel.gone')} action={<Button onClick={() => onSelect(null)}>{t('panel.deselect')}</Button>} />
          ) : (
            <EmptyState
              tone="bad"
              title={t('panel.failed')}
              action={<span className="flex gap-2"><Button onClick={() => void detail.refetch()}>{t('state.retry')}</Button><Button variant="ghost" onClick={() => onSelect(null)}>{t('panel.deselect')}</Button></span>}
            >
              {detail.error.message}
            </EmptyState>
          ))}
          {shownId !== null && detail.data && <Detail detail={detail.data} impact={impact} canOperate={canOperate} candidates={candidates} onSelect={onSelect} onLocate={onLocate} onScopeHost={onScopeHost} scopedHost={scopedHost} focusHops={focusHops} onFocusHops={onFocusHops} />}
        </div>
      </ScrollFade>
    </aside>
  );
}

/** When a node no longer seen was last seen, and by what; why, when nobody can look. */
function PresenceLine({ node }: { node: TopoNode }) {
  const { t } = useTranslation('topology');
  const timezone = useTimezone();
  const p = node.presence;
  const by = listText((p.sources ?? []).map(source => t(`presence.source.${source}`)));
  return (
    <p className="flex flex-wrap items-center gap-x-1.5 text-xs leading-5 text-muted">
      {p.state === 'unknown' && p.reason && <span>{t(`presence.reason.${p.reason}`)} ·</span>}
      {p.last_seen_at ? <>{t('presence.lastSeenAt')}<Ago at={p.last_seen_at} timezone={timezone} className="tabular-nums text-muted" /></> : t('presence.neverSeen')}
      {by && <span>· {by}</span>}
    </p>
  );
}

const changeTone: Record<string, 'ok' | 'info' | 'neutral' | 'warn' | 'bad'> = {
  unobserved: 'neutral',
  online: 'ok', pending: 'info', dormant: 'neutral', disconnected: 'warn', unknown: 'neutral', known_offline: 'neutral', removed: 'bad',
};

/** The node's presence over time, and its relations': the latest few, newest first. */
function Timeline({ id }: { id: number }) {
  const { t } = useTranslation('topology');
  const timezone = useTimezone();
  const timeline = usePresenceTimeline(id);
  const changes = [...(timeline.data?.changes ?? [])].reverse().filter(change => !(change.from_state === '' && change.to_state === 'online'));
  if (changes.length === 0) return null;
  return (
    <div className={section}>
      <h3 className={heading}>{t('presence.timeline')}</h3>
      <ol className="topo-history m-0 flex list-none flex-col gap-1.5 p-0 text-xs leading-5">
        {changes.slice(0, 8).map((change: PresenceChange) => (
          <li key={change.id} className="flex items-start gap-2">
            <StatusDot tone={changeTone[change.to_state] ?? 'neutral'} size="xs" className="mt-[7px]" />
            <span className="min-w-0 flex-1">
              <span className="text-fg/90">{change.node_id === id ? t(`presence.change.${change.to_state}`) : t('presence.relationChange', { name: change.name, state: t(`presence.change.${change.to_state}`) })}</span>
              {change.actor && <span className="text-dim"> · {change.actor}</span>}
            </span>
            <Ago at={change.at} timezone={timezone} className="shrink-0 tabular-nums text-dim" />
          </li>
        ))}
      </ol>
    </div>
  );
}

/** Why a relation is not live, as a prefix of its evidence line. */
function relationWhy(p: Presence | undefined, t: TFunction<'topology'>): string {
  if (!p) return '';
  if (p.state === 'unknown' && p.reason) return `${t(`presence.reason.${p.reason}`)} · `;
  if (p.state === 'disconnected' && p.reason === 'endpoint_down') return `${t(`presence.endpointDown.${p.basis || 'none'}`)} · `;
  if (p.state === 'pending' || p.state === 'dormant') return `${t(`presence.state.${p.state}`)} · `;
  return '';
}

/** A relation's evidence line: warn when it is no longer seen, faint when nobody can look. */
function relationTone(relation: NonNullable<NodeDetail['relations']>[number]): string {
  const state = observationState(relation);
  if (state === 'disconnected' || state === 'known_offline') return 'text-warn';
  if (state === 'unknown' || state === 'dormant' || state === 'unobserved') return 'text-dim';
  return 'text-muted';
}
