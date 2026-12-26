import { Box, Boxes, Container, Cpu, Globe, Network, Server } from 'lucide-react';
import { useContext } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge } from '../../ui';
import { NodeRestartMark } from '../restarts/RestartMark';
import type { TopoNode } from './api';
import { catalogEntry } from './catalog';
import { nodeDisplayName } from './format';
import { iconForKey } from './icons';
import { statusLabelKey, statusTone } from './labels';
import { InstanceNames } from './map/instanceNames';

/** Keep the node identity and recent restarts visible even when its health is no longer current. */
export function NodeHeading({ node }: { node: TopoNode }) {
  const { t } = useTranslation('topology');
  const label = useContext(InstanceNames).get(node.id);
  const Icon = node.kind === 'middleware' ? iconForKey(catalogEntry(node.subtype)?.family.icon)
    : { host: Server, service: Box, application: Boxes, container: Container, process: Cpu, external: Globe,
      cluster: Boxes, workload: Boxes, interface: Network, network_device: Network }[node.kind];
  return (
    <div className="flex items-center gap-2.5 pr-7">
      <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-accent-soft text-accent-fg"><Icon size={19} aria-hidden /></span>
      <h2 title={label && nodeDisplayName(node)} className="min-w-0 text-lg font-semibold leading-6 tracking-tight [overflow-wrap:anywhere]">
        {label ?? nodeDisplayName(node)}
      </h2>
      <span className="flex shrink-0 flex-col items-start gap-1 text-xs leading-5">
        {(!node.presence || node.presence.state === 'online' || node.presence.state === 'unknown') && (
          <Badge tone={statusTone[node.status]}>{t(statusLabelKey(node))}</Badge>
        )}
        {node.presence && node.presence.state !== 'online'
          ? <Badge tone={node.presence.state === 'disconnected' ? 'warn' : 'neutral'}>{t(`presence.state.${node.presence.state}`)}</Badge>
          : node.presence?.new ? <Badge tone="info">{t('presence.badge.new')}</Badge> : node.stale && <Badge tone="warn">{t('panel.stale')}</Badge>}
        <NodeRestartMark ids={[node.id]} />
      </span>
    </div>
  );
}
