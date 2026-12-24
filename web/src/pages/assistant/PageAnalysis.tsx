import { ChevronLeft, ChevronRight, PanelRightClose } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ReplyContent } from './ReplyContent';
import { stripReportProposal } from './reportProposal';
import { AssistantStepsContext, buildStepsLookup } from './MarkdownBlocks';
import { A2uiReplyContext, type A2uiReply } from '../../genui/context';
import { uiArgs } from '../../genui/format';
import { isShowUi } from '../../genui/ShownUi';
import type { PageSelectionRef, ReportSelectionRef } from '../../genui/selection';
import { assistantDock } from '../../lib/assistantDock';
import { formatClock, formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, IconButton, Segmented } from '../../ui';
import { originGroupCount } from './draft';
import type { Message } from './types';

type Origin = PageSelectionRef | ReportSelectionRef;
interface Analysis {
  question: Message;
  reply: Message;
  origins: Origin[];
}

/** Only the saved question and its explicit references establish provenance. No nearest-chart guesses. */
export function pageAnalyses(history: Message[], parents: ReadonlyMap<number, number>) {
  const sources = new Map<number, Origin[]>();
  const analyses: Analysis[] = [];
  let question: Message | undefined;
  for (const message of history) {
    if (message.role === 'user') {
      question = message.status === 'complete' && message.id > 0 ? message : undefined;
      if (!question) continue;
      const refs = message.selections?.length ? message.selections : message.selection ? [message.selection] : [];
      const parent = parents.get(message.id);
      // A plain follow-up from this open panel has a local parent. It sends no hidden attachments.
      const origins = !refs.length && parent ? sources.get(parent) ?? []
        : refs.flatMap(ref => ref.kind === 'page' || ref.kind === 'report' ? [ref] : sources.get(ref.message_id) ?? []);
      if (origins.length) sources.set(message.id, [...new Set(origins)]);
      continue;
    }
    if (!question) continue;
    const origins = sources.get(question.id);
    if (origins && message.status === 'complete' && message.id > 0) {
      sources.set(message.id, origins);
      if (message.steps?.some(step => isShowUi(step) && step.id > 0 && uiArgs(step.arguments))) {
        analyses.push({ question, reply: message, origins });
      }
    }
    question = undefined;
  }
  return analyses;
}

/** State lives with the drawer. The API remains the only source of messages and rendered figures. */
export function usePageAnalysis(id: string | undefined, history: Message[], working: boolean) {
  const parents = useMemo(() => new Map<number, number>(), [id]);
  const turns = useMemo(() => id ? pageAnalyses(history, parents) : [], [id, history, parents]);
  const [selected, setSelected] = useState<{ id: string; reply: number }>();
  const current = !working && selected?.id === id ? turns.find(turn => turn.reply.id === selected?.reply) : undefined;
  return {
    current,
    start(target: string, question: number, reply: number, plainFollowup: boolean) {
      if (current && plainFollowup) parents.set(question, current.reply.id);
      setSelected({ id: target, reply });
    },
    toolbar: id && turns.length && !working ? (
      <AnalysisToolbar turns={turns} current={current}
        onPick={turn => setSelected(turn && { id, reply: turn.reply.id })} />
    ) : null,
  };
}

function AnalysisToolbar({ turns, current, onPick }: {
  turns: Analysis[]; current?: Analysis; onPick: (turn?: Analysis) => void;
}) {
  const { t } = useTranslation('assistant');
  const index = current ? turns.indexOf(current) : -1;
  return (
    <div className="flex shrink-0 flex-wrap items-center justify-between gap-1 border-b border-line px-3 py-2">
      <Segmented size="sm" label={t('drawer.analysis')} value={current ? 'analysis' : 'chat'}
        options={[{ value: 'chat', label: t('drawer.chat') }, { value: 'analysis', label: t('drawer.analysis') }]}
        onChange={value => onPick(value === 'analysis' ? current ?? turns.at(-1) : undefined)} />
      {current && turns.length > 1 && (
        <span className="flex items-center gap-0.5 text-xs tabular-nums text-muted">
          <IconButton label={t('drawer.previousAnalysis')} disabled={index <= 0} onClick={() => onPick(turns[index - 1])}>
            <ChevronLeft size={14} aria-hidden />
          </IconButton>
          <span role="status">{index + 1} / {turns.length}</span>
          <IconButton label={t('drawer.nextAnalysis')} disabled={index === turns.length - 1} onClick={() => onPick(turns[index + 1])}>
            <ChevronRight size={14} aria-hidden />
          </IconButton>
        </span>
      )}
      <IconButton label={t('drawer.backToPage')} onClick={assistantDock.close}>
        <PanelRightClose size={15} aria-hidden />
      </IconButton>
    </div>
  );
}

export function PageAnalysis({ turn, historical, onSelect, selections, onAction, onNavigate, onConvert }: {
  turn: Analysis; historical: boolean; onConvert?: (id: number) => void;
} & Pick<A2uiReply, 'onSelect' | 'selections' | 'onAction' | 'onNavigate'>) {
  const { t } = useTranslation('assistant');
  const timezone = useTimezone();
  const { question, reply, origins } = turn;
  const lookup = useMemo(() => buildStepsLookup(reply.steps), [reply.steps]);
  const last = reply.steps?.at(-1);
  const text = reply.content || (last?.kind === 'model' && last.status === 'ok' ? last.text : '');
  const ui = useMemo<A2uiReply>(() => ({
    timezone, historical, viewId: reply.id, onAction: historical ? undefined : onAction, onNavigate,
    messageId: onSelect ? reply.id : undefined, onSelect,
    selections: selections?.filter(item => item.ref.message_id === reply.id),
  }), [timezone, historical, reply.id, onAction, onNavigate, onSelect, selections]);
  return (
    <section className="assistant-scroll" aria-label={t('drawer.analysis')}>
      <div className="assistant-content gap-3 [overflow-wrap:anywhere]">
        <div>
          <h3 className="m-0 whitespace-pre-wrap text-sm font-semibold leading-6">{question.content}</h3>
          <p className="m-0 mt-1 text-xs leading-5 text-muted">{reply.model_name} · <time dateTime={reply.created_at}>{formatRecent(reply.created_at, timezone)}</time></p>
        </div>
        <details className="border-b border-line pb-3 text-xs leading-5 text-muted">
          <summary className="cursor-pointer rounded text-accent-fg hover:underline">
            {t('drawer.sources')} · {t('drawer.sourceGroups', { groups: originGroupCount(origins), count: origins.length })}
          </summary>
          <ol className="m-0 mt-2 flex max-h-[30dvh] list-none flex-col gap-2 overflow-y-auto overscroll-contain p-0">
            {origins.map((ref, index) => (
              <li key={index}>
                {ref.kind === 'page' ? <>
                  <span className="block text-fg">{t('followup.page')} · {ref.page.label}</span>
                  <span className="block">{ref.page.scope} · {ref.page.source}</span>
                  <span>{formatClock(ref.page.captured_ms, timezone, true)}{timezone && ' · ' + timezone}</span>
                </> : (
                  <a className="text-accent-fg hover:underline"
                    href={'/reports/' + ref.report.id + '/v/' + ref.report.version + '?block=' + encodeURIComponent(ref.report.key)}>
                    {t('followup.report', ref.report)} · {ref.report.key}
                    {ref.rows?.length ? ' · ' + t('followup.rows', { rows: ref.rows.map(row => row + 1).join(', ') }) : ''}
                    {ref.from_ms != null && ref.to_ms != null && ' · ' + formatClock(ref.from_ms, timezone, true) + ' – ' + formatClock(ref.to_ms, timezone, true)}
                  </a>
                )}
              </li>
            ))}
          </ol>
        </details>
        <A2uiReplyContext.Provider value={ui}>
          <AssistantStepsContext.Provider value={lookup}>
            <ReplyContent body={stripReportProposal(text)} steps={reply.steps} />
          </AssistantStepsContext.Provider>
        </A2uiReplyContext.Provider>
        {onConvert && <Button size="sm" variant="ghost" className="self-start" onClick={() => onConvert(reply.id)}>{t('convert.actionTurn')}</Button>}
      </div>
    </section>
  );
}
