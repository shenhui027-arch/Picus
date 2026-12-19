import { ArrowLeft } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { usePageSubject, type PageSubject } from '../../lib/assistantDock';
import { formatDateTime, formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { AskAssistant, Badge, Button, DetailGrid, Drawer, EmptyState, IconButton, Labels, Swap, Table, TBody, Td, Th, THead, Tr, useKept, type DetailField } from '../../ui';
import { formatBytes } from '../devices/format';
import { useClusters, useIngressByName, useNode, useServiceByName, useWorkload } from './api';
import { portText } from './NetworkTab';
import {
  Age, Conditions, DetailSkeleton, EventList, Images, NodeStatus, PodRows, Ratio, Restarts, Section, StaleNote, SwapIn, ViewError, WorkloadStatus,
} from './parts';
import { PodView } from './PodDetail';
import { subjectOf, subjectValue, useDrawer, type Subject } from './url';

function NotFound() {
  const { t } = useTranslation('errors');
  return <EmptyState title={t('kube.object_not_found')} />;
}

const kindOf = (subject: Subject) => (subject.type === 'workload' ? subject.kind : { node: 'Node', pod: 'Pod', service: 'Service', ingress: 'Ingress' }[subject.type]);

/**
 * One drawer for every object on the page. Moving from a workload to its pod to the pod's node
 * changes what it shows in place (the content eases over), rather than closing and opening again.
 */
export function KubeDrawer({ cluster }: { cluster: number }) {
  const { t } = useTranslation('kube');
  const drawer = useDrawer();
  const subject = useKept(drawer.subject);
  const token = subject ? `${subject.type}:${subjectValue(subject)}` : '';
  const clusterName = useClusters().data?.items?.find(item => item.id === cluster)?.name;
  // Workloads and pods are what the assistant can look into; the other kinds declare nothing.
  const open = drawer.subject;
  const dockSubject: PageSubject | null = clusterName && open && (open.type === 'workload' || open.type === 'pod')
    ? { kind: 'kube_workload', id: `${clusterName}/${open.namespace}/${open.type === 'pod' ? 'Pod' : open.kind}/${open.name}`, name: open.name }
    : null;
  usePageSubject(dockSubject);
  return (
    <Drawer
      open={!!drawer.subject}
      onClose={drawer.close}
      width="w-[min(760px,100vw)]"
      title={subject && <Swap token={token} className="inline-flex min-w-0 items-center gap-2"><span className="break-all font-mono text-[15px]">{subject.name}</span></Swap>}
      meta={subject && (
        <Swap token={token} className="flex flex-wrap items-center gap-1.5 text-xs text-muted">
          <Badge tone="accent">{kindOf(subject)}</Badge>
          {subject.type !== 'node' && <span>{t('drawer.inNamespace', { namespace: subject.namespace })}</span>}
        </Swap>
      )}
      actions={(dockSubject || drawer.canGoBack) && (
        <>
          {/* The drawer is modal and would cover the assistant: close it first; the asked object is kept. */}
          {dockSubject && <AskAssistant subject={dockSubject} onAsk={drawer.close} />}
          {drawer.canGoBack && (
            <IconButton label={t('drawer.back')} onClick={drawer.back} className="size-8">
              <ArrowLeft size={16} aria-hidden />
            </IconButton>
          )}
        </>
      )}
    >
      {subject && (
        <SwapIn token={token} className="flex h-full flex-col">
          {subject.type === 'node' && <NodeView cluster={cluster} name={subject.name} />}
          {subject.type === 'workload' && <WorkloadView cluster={cluster} kind={subject.kind} namespace={subject.namespace} name={subject.name} />}
          {subject.type === 'pod' && <PodView cluster={cluster} namespace={subject.namespace} name={subject.name} />}
          {subject.type === 'service' && <ServiceView cluster={cluster} namespace={subject.namespace} name={subject.name} />}
          {subject.type === 'ingress' && <IngressView cluster={cluster} namespace={subject.namespace} name={subject.name} />}
        </SwapIn>
      )}
    </Drawer>
  );
}

const labelPreviewCount = 8;

function FoldableLabels({ labels }: { labels: Record<string, string> | null | undefined }) {
  const { t } = useTranslation(['kube', 'devices']);
  const [expanded, setExpanded] = useState(false);
  const entries = Object.entries(labels ?? {});
  if (entries.length <= labelPreviewCount) return <Labels labels={labels} />;
  const shown = expanded ? labels : Object.fromEntries(entries.slice(0, labelPreviewCount));
  return (
    <div className="flex flex-col gap-1.5">
      <Labels labels={shown} />
      <Button size="xs" variant="ghost" aria-expanded={expanded} onClick={() => setExpanded(v => !v)} className="-ml-2 w-fit text-accent-fg hover:text-accent-text">
        {expanded ? t('devices:containers.showLess') : t('detail.allPods', { count: entries.length })}
      </Button>
    </div>
  );
}

function NodeView({ cluster, name }: { cluster: number; name: string }) {
  const { t } = useTranslation('kube');
  const timezone = useTimezone();
  const drawer = useDrawer();
  const node = useNode(cluster, name);
  if (node.isPending) return <DetailSkeleton />;
  if (node.isError && !node.data) return <ViewError error={node.error} onRetry={() => void node.refetch()} />;
  const data = node.data;
  const taints = data.taints ?? [];
  const pods = data.pods ?? [];
  const hasLabels = Object.keys(data.labels ?? {}).length > 0;
  const fields: DetailField[] = [
    { label: t('columns.status'), value: <NodeStatus status={data.status} unschedulable={data.unschedulable} /> },
    { label: t('columns.roles'), value: (data.roles ?? []).length > 0 ? <span className="flex flex-wrap gap-1">{(data.roles ?? []).map(role => <Badge key={role}>{role}</Badge>)}</span> : null },
    { label: t('fields.kubelet'), value: data.version ? <span className="font-mono text-xs">{data.version}</span> : null },
    { label: t('columns.internalIP'), value: data.internal_ip ? <span className="font-mono text-xs">{data.internal_ip}</span> : null },
    { label: t('fields.ips'), value: (data.ips ?? []).length > 0 ? <span className="font-mono text-xs">{(data.ips ?? []).join(', ')}</span> : null },
    { label: t('fields.hostname'), value: data.hostname ? <span className="font-mono text-xs">{data.hostname}</span> : null },
    { label: t('fields.os'), value: data.os_image || null },
    { label: t('fields.kernel'), value: data.kernel ? <span className="font-mono text-xs">{data.kernel}</span> : null },
    { label: t('fields.runtime'), value: data.runtime ? <span className="font-mono text-xs">{data.runtime}</span> : null },
    { label: t('fields.arch'), value: data.arch || null },
    // A whole number of cores reads as "4 核"; a quantity with a unit ("3900m") is shown as the node reports it.
    { label: t('columns.cpu'), value: data.cpu ? (/^\d+(\.\d+)?$/.test(data.cpu) ? t('fields.cores', { count: Number(data.cpu), value: formatNumber(Number(data.cpu)) }) : data.cpu) : null },
    { label: t('columns.memory'), value: data.memory_bytes > 0 ? formatBytes(data.memory_bytes) : null },
    { label: t('columns.pods'), value: <span className="tabular-nums">{data.pod_count === null ? '—' : formatNumber(data.pod_count)}<span className="text-dim">/{formatNumber(data.pod_capacity)}</span></span> },
    { label: t('columns.pressure'), value: (data.pressures ?? []).length > 0 ? <span className="flex flex-wrap gap-1">{(data.pressures ?? []).map(item => <Badge key={item} tone="warn">{item}</Badge>)}</span> : t('detail.noPressure') },
    { label: t('columns.created'), value: formatDateTime(data.created_at, timezone ?? undefined) },
  ];
  if (taints.length === 0) fields.push({ label: t('detail.taints'), value: t('detail.none') });
  if (!hasLabels) fields.push({ label: t('detail.labels'), value: t('detail.none') });
  return (
    <>
      {node.isError && <StaleNote error={node.error} />}
      <Section title={t('detail.summary')}>
        <DetailGrid fields={fields} missing="—" />
      </Section>
      <Section title={t('detail.conditions')}><Conditions conditions={data.conditions} node /></Section>
      {taints.length > 0 && (
        <Section title={t('detail.taints')} count={taints.length}>
          <ul className="flex flex-col gap-1">
            {taints.map(taint => (
              <li key={`${taint.key}:${taint.effect}`} className="flex flex-wrap items-center gap-2 font-mono text-xs">
                <span className="text-code-fg">{taint.key}{taint.value ? `=${taint.value}` : ''}</span>
                <Badge tone={taint.effect === 'NoExecute' ? 'bad' : taint.effect === 'NoSchedule' ? 'warn' : 'neutral'}>{taint.effect}</Badge>
              </li>
            ))}
          </ul>
        </Section>
      )}
      <Section title={t('detail.events')} count={(data.events ?? []).length}><DrawerEvents events={data.events} namespace="" /></Section>
      <Section
        title={t('detail.pods')}
        count={pods.length}
        actions={pods.length > 0 && <Link to={`/kube/${cluster}/pods?on_node=${encodeURIComponent(data.name)}`} className="motion-fast text-xs text-accent-fg transition-colors hover:text-accent-text">{t('detail.podsOnNode')}</Link>}
      >
        <PodRows pods={pods} onOpen={pod => drawer.open({ type: 'pod', namespace: pod.namespace, name: pod.name })} />
      </Section>
      {hasLabels && <Section title={t('detail.labels')} count={Object.keys(data.labels ?? {}).length}><FoldableLabels labels={data.labels} /></Section>}
    </>
  );
}

function DrawerEvents({ events, namespace }: { events: Parameters<typeof EventList>[0]['events']; namespace: string }) {
  const drawer = useDrawer();
  return (
    <EventList
      events={events}
      onObject={event => {
        const subject = subjectOf(event.object.kind, event.namespace || namespace, event.object.name);
        if (subject) drawer.open(subject);
      }}
    />
  );
}

function WorkloadView({ cluster, kind, namespace, name }: { cluster: number; kind: string; namespace: string; name: string }) {
  const { t } = useTranslation('kube');
  const timezone = useTimezone();
  const drawer = useDrawer();
  const workload = useWorkload(cluster, { kind, namespace, name });
  if (workload.isPending) return <DetailSkeleton />;
  if (workload.isError && !workload.data) return <ViewError error={workload.error} onRetry={() => void workload.refetch()} />;
  const data = workload.data;
  const replicas = data.kind !== 'Job' && data.kind !== 'CronJob';
  const hasSelector = Object.keys(data.selector ?? {}).length > 0;
  const hasLabels = Object.keys(data.labels ?? {}).length > 0;
  const fields: DetailField[] = [
    { label: t('columns.status'), value: <WorkloadStatus status={data.status} /> },
    { label: t('columns.namespace'), value: data.namespace },
  ];
  if (replicas) {
    fields.push(
      { label: t('columns.ready'), value: <Ratio ready={data.ready} total={data.desired} /> },
      { label: t('fields.updated'), value: <span className="tabular-nums">{formatNumber(data.updated)}</span> },
      { label: t('fields.available'), value: <span className="tabular-nums">{formatNumber(data.available)}</span> },
      { label: t('fields.strategy'), value: data.strategy || null },
    );
  }
  if (data.kind === 'Job') {
    fields.push(
      { label: t('fields.succeeded'), value: <span className="tabular-nums">{formatNumber(data.succeeded ?? 0)}</span> },
      { label: t('fields.failed'), value: <span className={(data.failed ?? 0) > 0 ? 'font-semibold tabular-nums text-bad' : 'tabular-nums'}>{formatNumber(data.failed ?? 0)}</span> },
      { label: t('fields.active'), value: <span className="tabular-nums">{formatNumber(data.active ?? 0)}</span> },
      { label: t('fields.started'), value: data.started_at ? formatDateTime(data.started_at, timezone ?? undefined) : null },
      { label: t('fields.finished'), value: data.finished_at ? formatDateTime(data.finished_at, timezone ?? undefined) : null },
    );
  }
  if (data.kind === 'CronJob') {
    fields.push(
      { label: t('fields.schedule'), value: data.schedule ? <span className="font-mono text-xs">{data.schedule}</span> : null },
      { label: t('fields.lastSchedule'), value: data.last_schedule ? <Age at={data.last_schedule} /> : null },
      { label: t('fields.active'), value: <span className="tabular-nums">{formatNumber(data.active ?? 0)}</span> },
    );
  }
  fields.push(
    { label: t('columns.restarts'), value: <Restarts value={data.restarts} /> },
    { label: t('columns.created'), value: formatDateTime(data.created_at, timezone ?? undefined) },
  );
  if (!hasSelector) fields.push({ label: t('detail.selector'), value: t('detail.none') });
  if (!hasLabels) fields.push({ label: t('detail.labels'), value: t('detail.none') });
  const images = data.images ?? [];
  return (
    <>
      {workload.isError && <StaleNote error={workload.error} />}
      <Section title={t('detail.summary')}><DetailGrid fields={fields} missing="—" /></Section>
      <Section title={t('columns.images')} count={images.length}>
        {images.length === 0 ? <Images images={images} /> : (
          <ul className="flex flex-col gap-1">{images.map(image => <li key={image} className="break-all font-mono text-xs text-code-fg">{image}</li>)}</ul>
        )}
      </Section>
      <Section title={t('detail.conditions')}><Conditions conditions={data.conditions} /></Section>
      <Section title={t('detail.events')} count={(data.events ?? []).length}><DrawerEvents events={data.events} namespace={data.namespace} /></Section>
      <Section title={t('detail.pods')} count={(data.pods ?? []).length}>
        <PodRows pods={data.pods} showNode onOpen={pod => drawer.open({ type: 'pod', namespace: pod.namespace, name: pod.name })} />
      </Section>
      {hasSelector && <Section title={t('detail.selector')} count={Object.keys(data.selector ?? {}).length}><FoldableLabels labels={data.selector} /></Section>}
      {hasLabels && <Section title={t('detail.labels')} count={Object.keys(data.labels ?? {}).length}><FoldableLabels labels={data.labels} /></Section>}
    </>
  );
}

function ServiceView({ cluster, namespace, name }: { cluster: number; namespace: string; name: string }) {
  const { t } = useTranslation('kube');
  const timezone = useTimezone();
  const service = useServiceByName(cluster, { namespace, name });
  if (service.isPending) return <DetailSkeleton />;
  if (service.isError && !service.data) return <ViewError error={service.error} onRetry={() => void service.refetch()} />;
  const data = service.item;
  if (!data) return <NotFound />;
  const ports = data.ports ?? [];
  const hasSelector = Object.keys(data.selector ?? {}).length > 0;
  const fields: DetailField[] = [
    { label: t('columns.type'), value: <Badge>{data.type}</Badge> },
    { label: t('columns.namespace'), value: data.namespace },
    { label: t('columns.clusterIP'), value: data.cluster_ip ? <span className="font-mono text-xs">{data.cluster_ip}</span> : null },
    { label: t('fields.externalIPs'), value: (data.external_ips ?? []).length > 0 ? <span className="font-mono text-xs">{(data.external_ips ?? []).join(', ')}</span> : null },
    { label: t('columns.backends'), value: data.pods_ready === null || data.pods_total === null ? null : <Ratio ready={data.pods_ready} total={data.pods_total} /> },
    { label: t('columns.created'), value: formatDateTime(data.created_at, timezone ?? undefined) },
  ];
  if (!hasSelector) fields.push({ label: t('detail.selector'), value: t('detail.none') });
  return (
    <>
      {service.isError && <StaleNote error={service.error} />}
      <Section title={t('detail.summary')}>
        <DetailGrid fields={fields} missing="—" />
      </Section>
      <Section title={t('columns.ports')} count={ports.length}>
        {ports.length === 0 ? <p className="text-[13px] text-dim">{t('detail.none')}</p> : (
          <div className="overflow-x-auto rounded-lg border border-panel-2">
            <Table>
              <THead><Tr><Th>{t('fields.portName')}</Th><Th>{t('fields.port')}</Th><Th>{t('fields.targetPort')}</Th><Th>{t('fields.nodePort')}</Th><Th>{t('fields.protocol')}</Th></Tr></THead>
              <TBody>
                {ports.map(port => (
                  <Tr key={`${port.name ?? ''}-${portText(port)}`}>
                    <Td className="font-mono text-xs">{port.name || <span className="text-dim">—</span>}</Td>
                    <Td className="font-mono text-xs">{port.port}</Td>
                    <Td className="font-mono text-xs">{port.target_port || <span className="text-dim">—</span>}</Td>
                    <Td className="font-mono text-xs">{port.node_port || <span className="text-dim">—</span>}</Td>
                    <Td className="text-muted">{port.protocol}</Td>
                  </Tr>
                ))}
              </TBody>
            </Table>
          </div>
        )}
      </Section>
      {hasSelector && <Section title={t('detail.selector')} count={Object.keys(data.selector ?? {}).length}><FoldableLabels labels={data.selector} /></Section>}
    </>
  );
}

function IngressView({ cluster, namespace, name }: { cluster: number; namespace: string; name: string }) {
  const { t } = useTranslation('kube');
  const timezone = useTimezone();
  const drawer = useDrawer();
  const ingress = useIngressByName(cluster, { namespace, name });
  if (ingress.isPending) return <DetailSkeleton />;
  if (ingress.isError && !ingress.data) return <ViewError error={ingress.error} onRetry={() => void ingress.refetch()} />;
  const data = ingress.item;
  if (!data) return <NotFound />;
  const rules = data.rules ?? [];
  const list = (values: string[] | null) => ((values ?? []).length > 0 ? <span className="font-mono text-xs">{(values ?? []).join(', ')}</span> : null);
  return (
    <>
      {ingress.isError && <StaleNote error={ingress.error} />}
      <Section title={t('detail.summary')}>
        <DetailGrid missing="—" fields={[
          { label: t('columns.namespace'), value: data.namespace },
          { label: t('columns.class'), value: data.class || null },
          { label: t('columns.hosts'), value: list(data.hosts) },
          { label: t('fields.tlsHosts'), value: list(data.tls_hosts) },
          { label: t('columns.addresses'), value: list(data.addresses) },
          { label: t('columns.created'), value: formatDateTime(data.created_at, timezone ?? undefined) },
        ]} />
      </Section>
      <Section title={t('columns.rules')} count={rules.length}>
        {rules.length === 0 ? <p className="text-[13px] text-dim">{t('detail.none')}</p> : (
          <div className="overflow-x-auto rounded-lg border border-panel-2">
            <Table>
              <THead><Tr><Th>{t('fields.host')}</Th><Th>{t('fields.path')}</Th><Th>{t('fields.backend')}</Th></Tr></THead>
              <TBody>
                {rules.map((rule, index) => (
                  <Tr key={`${rule.host}${rule.path}${index}`}>
                    <Td className="font-mono text-xs">{rule.host || '*'}</Td>
                    <Td className="font-mono text-xs">{rule.path || '/'}{rule.path_type && <span className="ml-1.5 font-sans text-dim">{rule.path_type}</span>}</Td>
                    <Td className="font-mono text-xs">
                      {rule.service ? (
                        <button type="button" onClick={() => drawer.open({ type: 'service', namespace: data.namespace, name: rule.service })} className="motion-fast transition-colors hover:text-accent-fg">
                          {rule.service}{rule.port && <span className="text-dim">:{rule.port}</span>}
                        </button>
                      ) : <span className="text-dim">—</span>}
                    </Td>
                  </Tr>
                ))}
              </TBody>
            </Table>
          </div>
        )}
      </Section>
    </>
  );
}
