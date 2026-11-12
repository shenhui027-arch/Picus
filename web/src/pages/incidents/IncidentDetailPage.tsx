import { ChevronLeft } from 'lucide-react';
import { useState } from 'react';
import { Link, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { useMe } from '../../lib/session';
import { Button, EmptyState, Panel, StatusPill, type Tone } from '../../ui';
import { useIncident, useIncidentAction, type Incident, type IncidentActionInput, type TimelineEntry } from './api';
import { assigneeName, IncidentStatusPill, SeverityBadge } from './parts';
import { formatAgo, formatTime, useTimezone } from './time';

const kindLabel: Record<TimelineEntry['kind'], string> = { alert: '告警', human: '人工', system: '系统', ai: 'AI' };
const kindTone: Record<Exclude<TimelineEntry['kind'], 'system'>, Tone> = { alert: 'bad', human: 'neutral', ai: 'accent' };

function KindChip({ kind }: { kind: TimelineEntry['kind'] }) {
  if (kind === 'system') return <span className="inline-block shrink-0 whitespace-nowrap rounded bg-panel-2 px-1.5 text-xs font-semibold leading-5 text-dim">{kindLabel.system}</span>;
  return <StatusPill tone={kindTone[kind]}>{kindLabel[kind]}</StatusPill>;
}

const backLink = (
  <Link to="/incidents" className="inline-flex items-center gap-1 text-[13px] text-muted hover:text-fg">
    <ChevronLeft size={14} aria-hidden />返回事件列表
  </Link>
);

/** The actions a person can take on an incident; each is enabled only where its state allows it. */
function Actions({ incident }: { incident: Incident }) {
  const me = useMe();
  const action = useIncidentAction(String(incident.id));
  const [confirmingClose, setConfirmingClose] = useState(false);
  const [confirmingTakeover, setConfirmingTakeover] = useState(false);
  const canOperate = me.data?.role === 'admin' || me.data?.role === 'operator';
  const run = (input: IncidentActionInput) => action.mutate(input, { onSuccess: () => { setConfirmingClose(false); setConfirmingTakeover(false); } });

  // Taking an incident from someone else needs a confirmation; the server refuses it otherwise.
  const mine = !!incident.assignee && me.data?.username === incident.assignee;
  const takeover = !!incident.assignee && !mine;
  const ackReason = incident.status === 'closed' ? '事件已关闭' : mine && incident.status !== 'firing' ? '你已经是这个事件的负责人' : null;

  const closedReason = incident.status === 'closed' ? '事件已关闭' : null;
  const resolvedReason = closedReason ?? (incident.status === 'resolved' ? '事件已经是已恢复状态' : null);
  const gate = (stateReason: string | null) => {
    const reason = canOperate ? stateReason : '只有运维及以上角色可以操作事件';
    return { disabled: !!reason || action.isPending, title: reason ?? undefined };
  };

  return (
    <div className="flex flex-wrap items-start gap-2">
      {confirmingTakeover ? (
        <span className="inline-flex items-center gap-2 text-[13px]">
          <span className="text-muted">当前负责人是 {assigneeName(incident)}，确认接手？</span>
          <Button disabled={action.isPending} onClick={() => run({ action: 'acknowledge', takeover: true })}>确认接手</Button>
          <Button variant="ghost" onClick={() => setConfirmingTakeover(false)}>取消</Button>
        </span>
      ) : (
        <Button {...gate(ackReason)} onClick={() => (takeover ? setConfirmingTakeover(true) : run({ action: 'acknowledge' }))}>{takeover ? '接手' : '认领'}</Button>
      )}
      <Button variant="success" {...gate(resolvedReason)} onClick={() => run({ action: 'resolve' })}>标记已恢复</Button>
      {confirmingClose ? (
        <span className="inline-flex items-center gap-2 text-[13px]">
          <span className="text-muted">关闭后不能再改动，确认？</span>
          <Button variant="danger" disabled={action.isPending} onClick={() => run({ action: 'close' })}>确认关闭</Button>
          <Button variant="ghost" onClick={() => setConfirmingClose(false)}>取消</Button>
        </span>
      ) : (
        <Button {...gate(closedReason)} onClick={() => setConfirmingClose(true)}>关闭</Button>
      )}
      {action.isError && <p role="alert" className="basis-full text-[13px] text-bad">{action.error.message}</p>}
    </div>
  );
}

export function IncidentDetailPage() {
  const { id = '' } = useParams();
  const detail = useIncident(id);
  const timezone = useTimezone();

  if (detail.isPending) return <p role="status" className="px-7 py-5 text-[13px] text-muted">正在载入事件</p>;
  if (detail.isError) {
    const missing = detail.error instanceof ApiError && detail.error.status === 404;
    return (
      <div className="flex flex-col gap-3 px-7 py-5">
        {backLink}
        <Panel>
          <EmptyState tone={missing ? 'neutral' : 'bad'} title={missing ? '事件不存在' : '事件读取失败'} action={missing ? undefined : <Button onClick={() => void detail.refetch()}>重试</Button>}>
            {missing ? '它可能已被清理，或者链接有误。' : detail.error.message}
          </EmptyState>
        </Panel>
      </div>
    );
  }

  const { incident, timeline } = detail.data;
  const labels = Object.entries(incident.labels ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const times = timeline.map(entry => formatTime(entry.at, timezone));
  const timeWidth = times.some(time => time.length > 5) ? 'w-[84px]' : 'w-11';

  return (
    <div>
      <header className="flex flex-wrap items-start gap-x-4 gap-y-2.5 border-b border-panel-2 px-7 py-4">
        <div className="flex min-w-0 flex-[1_1_420px] flex-col gap-1.5">
          {backLink}
          <h1 className="text-lg font-semibold leading-[26px]">{incident.title}</h1>
          <div className="flex flex-wrap items-center gap-2 text-xs leading-5">
            <SeverityBadge severity={incident.severity} />
            <IncidentStatusPill status={incident.status} />
            <span className="text-muted">#{incident.id} · {incident.group_key}</span>
          </div>
          <div className="flex flex-wrap gap-x-5 gap-y-1 text-[13px] text-muted">
            <span>服务 <span className="font-mono text-xs text-fg">{incident.service || '—'}</span></span>
            <span>开始 {formatTime(incident.started_at, timezone)}</span>
            <span>最近一次 {formatAgo(incident.last_seen_at)}</span>
            <span>告警 {incident.alert_count} 条（当前触发 {incident.firing_count} 条）</span>
            <span>负责人 {assigneeName(incident) ? <span className="text-fg">{assigneeName(incident)}</span> : '未认领'}</span>
          </div>
        </div>
        <Actions incident={incident} />
      </header>

      <div className="flex flex-col gap-4 px-7 pb-7 pt-5">
        <Panel title="根因报告">
          <p className="px-4 py-3.5 text-[13px] leading-5 text-muted">AI 调查尚未实现。以后这里会显示带依据的根因候选，由人确认后才算结论。</p>
        </Panel>
        <div className="flex flex-wrap items-start gap-4">
          <Panel title={<>时间线 <span className="font-normal text-dim">· {timeline.length} 条</span></>} className="min-w-0 flex-[999_1_520px]">
            <ul className="text-[13px] leading-5">
              {timeline.map((entry, index) => (
                <li key={entry.id} className="flex gap-3 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
                  <time dateTime={entry.at} className={`${timeWidth} shrink-0 tabular-nums text-dim`}>{times[index]}</time>
                  <span className="self-start"><KindChip kind={entry.kind} /></span>
                  <span className="min-w-0 flex-1 break-words">{entry.kind === 'human' && entry.actor && <span className="font-medium">{entry.actor} </span>}{entry.text}</span>
                </li>
              ))}
            </ul>
          </Panel>
          <Panel title="标签" className="min-w-0 flex-[1_1_320px]">
            <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-5 gap-y-1.5 px-4 py-3 text-[13px]">
              <dt className="text-muted">归并键</dt>
              <dd className="break-all font-mono text-xs leading-5">{incident.group_key}</dd>
              {labels.map(([key, value]) => (
                <div key={key} className="contents">
                  <dt className="font-mono text-xs leading-5 text-muted">{key}</dt>
                  <dd className="break-all font-mono text-xs leading-5">{value}</dd>
                </div>
              ))}
            </dl>
          </Panel>
        </div>
      </div>
    </div>
  );
}
