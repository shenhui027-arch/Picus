import { useTranslation } from 'react-i18next';
import { NodeRestartMark } from '../../restarts/RestartMark';
import { reasonText } from '../format';
import type { MapComponent } from './api';
import type { DeployChip } from './deployModel';

type ComponentTooltipProps =
  | { view: 'flow'; component: MapComponent; techLine: string; hostById: ReadonlyMap<number, { name: string }> }
  | { view: 'deploy'; component: MapComponent | undefined; chip: DeployChip }
  | { view: 'arch'; component: MapComponent; targets: string[] };

const titleClass = {
  flow: 'text-[13px] font-semibold text-fg',
  deploy: 'font-mono text-[13px] font-semibold text-fg',
  arch: 'min-w-0 font-mono text-xs font-semibold text-fg',
};

/** Deployment chips describe only this host. Architecture uses the same restart projection as its SVG. */
export function ComponentTooltip(props: ComponentTooltipProps) {
  const { t } = useTranslation('topology');
  const name = props.view === 'deploy' ? props.chip.fullName : props.component.fullName ?? props.component.name;
  const status = props.view === 'deploy' ? props.chip.status : props.component.status;
  const member = props.view === 'deploy' ? props.chip.member : undefined;
  const reason = props.component?.reason;
  return (
    <div className="flex flex-col gap-1">
      <div className="flex items-center justify-between gap-3">
        <span className={titleClass[props.view]}>{name}</span>
        <span className="shrink-0 text-[11px] text-muted">{t(`status.${status}`)}</span>
      </div>
      {props.view === 'flow' && (
        <>
          <p className="text-xs text-dim">{props.techLine}</p>
          <NodeRestartMark ids={props.component.node_ids} variant="details" />
        </>
      )}
      {member && (
        <p className="text-xs text-muted">
          {t('deploy.unitMemberTip', { index: member.index, total: member.total })}
          {member.role === 'primary'
            ? ` · ${t('deploy.rolePrimary')}`
            : member.role === 'replica'
              ? ` · ${t('deploy.roleReplica')}`
              : ''}
        </p>
      )}
      {reason && (
        <p className={props.view === 'arch' ? 'text-[11px] text-muted' : 'text-xs text-muted'}>
          {reasonText(reason)}
        </p>
      )}
      {props.view === 'flow' && !props.component.fullName && props.component.host_ids.length > 0 && (
        <p className="font-mono text-[11px] text-dim">
          {props.component.host_ids.map(hid => props.hostById.get(hid)?.name ?? `#${hid}`).join(', ')}
        </p>
      )}
      {props.view === 'deploy' && <NodeRestartMark ids={props.chip.nodeIds} variant="details" />}
      {props.view === 'arch' && props.targets.length > 0 && (
        <p className="text-[11px] text-dim">
          {t('arch.hoverChipRelations', { targets: props.targets.join(', ') })}
        </p>
      )}
    </div>
  );
}
