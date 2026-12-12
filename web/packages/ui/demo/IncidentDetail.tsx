import { useRef, useState } from 'react';
import { ArrowLeft, Check, MessageSquare, Plus, RotateCcw, Sparkles, X } from 'lucide-react';
import {
  Badge, Button, DetailHeader, Disclosure, IconButton, Input, SeriesLegend, StatusDot,
  Table, TableScroll, TBody, Td, Th, THead, Timeline, TimelineItem, Tr,
} from '../src/index';
import type { Incident } from './Events';
import './review.css';

type Decision = 'pending' | 'accepted' | 'rejected';

function at(time: string, minutes: number) {
  const [hour, minute] = time.split(':').map(Number);
  return new Date(Date.UTC(2000, 0, 1, hour, minute + minutes)).toISOString().slice(11, 16);
}

function Evidence({ incident }: { incident: Incident }) {
  const { metric, unit, threshold, values, time } = incident;
  const [only, setOnly] = useState<'measured' | 'threshold' | null>(null);
  const peak = Math.max(threshold, ...values);
  const count = values.filter(value => value > threshold).length;
  const x = (i: number) => 100 * i / (values.length - 1);
  const y = (v: number) => 100 - 100 * v / peak;
  const series = [
    { value: 'measured', label: metric, color: 'var(--picus-accent-fg)' },
    { value: 'threshold', label: `阈值 ${threshold} ${unit}`, color: 'var(--picus-warn)' },
  ] as const;
  return (
    <>
      <figure className="review-plot">
        <figcaption><strong>{metric} · {unit}</strong><span>每分钟采样</span></figcaption>
        <div className="review-graph">
          <span>{peak}</span><span>0</span>
          <svg viewBox="0 0 100 100" preserveAspectRatio="none" role="img"
            aria-label={`${metric}，${values.length} 个采样点，峰值 ${peak} ${unit}，${count} 次超出阈值`}>
            {[0, 25, 50, 75, 100].map(row => <path key={row} d={`M0 ${row}H100`} stroke="var(--picus-line)" />)}
            {only !== 'measured' && <path d={`M0 ${y(threshold)}H100`} stroke={series[1].color} strokeDasharray="5 4" strokeWidth="1.5" />}
            {only !== 'threshold' && <polyline points={values.map((v, i) => `${x(i)},${y(v)}`).join(' ')}
              stroke={series[0].color} fill="none" strokeWidth="2.4" strokeLinejoin="round" />}
          </svg>
        </div>
        <div className="review-times">
          {[0, Math.floor(values.length / 2), values.length - 1].map(i => (
            <span key={i} style={{ left: x(i) + '%' }}>{at(time, i - values.length + 1)}</span>
          ))}
        </div>
        <SeriesLegend label="单独显示一条曲线，再按一次恢复全部" items={series} value={only} onChange={setOnly} />
      </figure>
      <Disclosure title="采样明细" summary={`${count} 次超过阈值 · 共 ${values.length} 次`}>
        <TableScroll aria-label="采样明细">
          <Table aria-label={metric}>
            <THead><Tr><Th>时间</Th><Th align="right">{metric} ({unit})</Th><Th align="right">阈值</Th><Th>状态</Th></Tr></THead>
            <TBody>
              {values.map((value, i) => (
                <Tr key={i}>
                  <Td>{at(time, i - values.length + 1)}</Td>
                  <Td align="right">{value}</Td><Td align="right">{threshold}</Td>
                  <Td>{value > threshold ? <Badge tone="warn">超过阈值</Badge> : '正常'}</Td>
                </Tr>
              )).reverse()}
            </TBody>
          </Table>
        </TableScroll>
      </Disclosure>
    </>
  );
}

/** Purely local review exercise. No API, session, model or saved decision. */
export function IncidentDetail({ incident, onBack }: { incident: Incident; onBack: () => void }) {
  const { title, service, time, level, id, metric, threshold, unit, values, phase } = incident;
  const [decision, setDecision] = useState<Decision>('pending');
  const [draft, setDraft] = useState('');
  const note = useRef<HTMLInputElement>(null);
  const [history, setHistory] = useState<string[]>([]);
  const first = values.findIndex(value => value > threshold);
  const last = values[values.length - 1];
  function decide(next: Decision) {
    setDecision(next);
    setHistory([next === 'pending' ? '撤销复核' : next === 'accepted' ? '已采纳异常判断' : '已驳回异常判断', ...history]);
  }
  return (
    <article className="review">
      <DetailHeader title={title}
        back={<button type="button" onClick={onBack}><ArrowLeft size={15} />事件工作台</button>}
        metadata={<>
          <Badge tone={level === 1 ? 'bad' : level === 2 ? 'warn' : 'info'}>P{level}</Badge>
          <StatusDot tone={(['warn', 'info', 'ok'] as const)[phase]} />{['待处理', '处理中', '已恢复'][phase]}
          <span>INC-{id}</span><Badge>{service}</Badge><span>{time} 触发</span><Badge>示例数据</Badge>
        </>}
        actions={<Button size="sm" onClick={() => note.current?.focus()}>
          <MessageSquare size={14} />添加备注
        </Button>} />
      <div className="review-layout">
        <section className="review-primary">
          <h2><Sparkles size={17} />调查复核<Badge tone={decision === 'pending' ? 'warn' : decision === 'accepted' ? 'ok' : 'neutral'}>
            {decision === 'pending' ? '待复核' : decision === 'accepted' ? '已采纳' : '已驳回'}</Badge></h2>
          <div className="review-finding">
            <strong>{service} · {metric}超过 {threshold} {unit}</strong>
            <p>在这组样本中，{at(time, first - values.length + 1)} 首次超出阈值，触发时读数为 {last} {unit}。仅凭该指标无法确认根因。</p>
          </div>
          <div className="review-actions">
            {decision === 'pending' ? <>
              <Button variant="primary" onClick={() => decide('accepted')}><Check size={15} />采纳判断</Button>
              <Button onClick={() => decide('rejected')}><X size={15} />驳回</Button>
            </> : <Button onClick={() => decide('pending')}><RotateCcw size={14} />撤销复核</Button>}
            <span role="status">{decision === 'pending' ? '人工复核，仅本页有效' : '已记入示例时间线'}</span>
          </div>
          <Evidence incident={incident} />
        </section>
        <aside className="review-side">
          <h2>时间线<span>{history.length + 2}</span></h2>
          <form onSubmit={event => {
            event.preventDefault();
            if (!draft.trim()) return;
            setHistory([`备注 · ${draft.trim()}`, ...history]);
            setDraft('');
          }}>
            <Input ref={note} aria-label="备注" placeholder="添加备注…" maxLength={200} value={draft} onChange={event => setDraft(event.target.value)} />
            <IconButton label="提交备注" type="submit" size="md" disabled={!draft.trim()}><Plus size={16} /></IconButton>
          </form>
          <Timeline aria-label="复核记录" aria-live="polite" aria-relevant="additions">
            {history.map((entry, i) => (
              <TimelineItem key={history.length - i} icon={<MessageSquare size={12} />} time="刚刚">{entry}</TimelineItem>
            ))}
            <TimelineItem icon={<Sparkles size={12} />} time={at(time, 1)}>已整理 {values.length} 个采样点，等待复核</TimelineItem>
            <TimelineItem time={time}>{service} 触发告警</TimelineItem>
          </Timeline>
          <Disclosure title="标签" summary="2"><div className="review-tags"><Badge>{service}</Badge><Badge>P{level}</Badge></div></Disclosure>
        </aside>
      </div>
    </article>
  );
}
