import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useLocation, useSearchParams } from 'react-router';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, Panel, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner } from '../../ui';
import { formatMetricValue } from '../reports/format';
import { AiMark } from './parts';
import { episodeSelection, usePostmortemView, type AiField, type EpisodeSummary, type PostmortemView } from './api';

/** Compare saved revisions without replacing either the editor or its unsaved changes. */
function Comparison({ left, right, headings }: { left: PostmortemView; right: PostmortemView; headings: string[] }) {
  const { t } = useTranslation('postmortem');
  const seconds = (value?: number | null) => value == null ? '—' : formatMetricValue(value, 's');
  const rows: [string, (view: PostmortemView) => string | undefined, AiField?][] = [
    [t('durations.duration'), v => seconds(v.durations?.duration_seconds)],
    [t('durations.detect'), v => seconds(v.durations?.detect_seconds)],
    [t('durations.recover'), v => seconds(v.durations?.recover_seconds)],
    [t('fields.summary'), v => v.postmortem?.summary, 'summary'],
    [t('fields.rootCause'), v => v.postmortem?.root_cause, 'root_cause'],
    [t('fields.lessons'), v => v.postmortem?.lessons, 'lessons'],
    [t('fields.actionItems'), v => v.postmortem?.action_items?.map(item => [
      t(`history.status.${item.status}`), item.text, item.evidence && `${t('items.evidence')} · ${item.evidence}`,
    ].filter(Boolean).join(' · ')).join('\n')],
  ];
  return (
    <Panel className="ui-reveal">
      <table className="w-full table-fixed text-start text-[13px] leading-5">
        <caption className="px-3 pt-2.5 text-start text-xs text-muted">{t('rounds.saved')}</caption>
        <thead><tr>
          <th scope="col" className="w-[112px] px-3 py-2 text-start font-medium text-muted sm:w-36">{t('rounds.field')}</th>
          {headings.map((heading, i) => <th key={i} scope="col" className="break-words px-2 py-2 text-start font-semibold">{heading}</th>)}
        </tr></thead>
        <tbody>{rows.map(([label, value, field]) => (
          <tr className="border-t border-panel-2 align-top" key={label}>
            <th scope="row" className="px-3 py-2 text-start font-normal text-muted">{label}</th>
            {[left, right].map((v, i) => (
              <td key={i} className="whitespace-pre-wrap px-2 py-2 tabular-nums [overflow-wrap:anywhere]">
                {field && v.postmortem?.ai_fields?.includes(field) && <div className="mb-1"><AiMark /></div>}
                {value(v)?.trim() || '—'}
              </td>
            ))}
          </tr>
        ))}</tbody>
      </table>
    </Panel>
  );
}

export function EpisodePicker({ view, incidentId, disabled }: { view: PostmortemView; incidentId: number; disabled: boolean }) {
  const { t } = useTranslation('postmortem');
  const timezone = useTimezone();
  const [params, setParams] = useSearchParams();
  const { state } = useLocation();
  const [compare, setCompare] = useState('');
  const other = usePostmortemView(incidentId, compare, !!compare);
  const rounds = view.episodes;
  const selected = rounds.find(r => r.episode_id !== null
    ? r.episode_id === view.selected_episode_id
    : r.postmortem_id === view.postmortem?.id);
  const name = (r: EpisodeSummary) => r.episode_number == null
    ? t('rounds.unassigned', { id: r.postmortem_id })
    : t('rounds.number', { number: r.episode_number });
  const label = (r: EpisodeSummary, status = r.status) => [name(r), status ? t(`status.${status}`) : t('rounds.empty')].join(' · ');
  const item = (r: EpisodeSummary) => (
    <SelectItem key={episodeSelection(r)} value={episodeSelection(r)}>{label(r)}</SelectItem>
  );
  const change = (value: string) => {
    const next = new URLSearchParams(params);
    next.delete('postmortem_id');
    next.delete('episode_id');
    new URLSearchParams(value).forEach((v, key) => next.set(key, v));
    setParams(next, { state });
  };
  const candidates = rounds.filter(r => r !== selected && r.postmortem_id !== null);
  const reference = candidates.find(r => episodeSelection(r) === compare);
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <Select value={selected ? episodeSelection(selected) : ''} onValueChange={change} disabled={disabled}>
          <SelectTrigger aria-label={t('rounds.choose')} className="w-auto min-w-44 max-w-full"
            autoFocus={!!selected?.episode_id && state?.clueEpisode === selected.episode_id}>
            <SelectValue placeholder={t('rounds.choose')}>{selected && label(selected)}</SelectValue>
          </SelectTrigger>
          <SelectContent>{rounds.map(item)}</SelectContent>
        </Select>
        {selected?.started_at && (
          <time className="text-[13px] tabular-nums text-muted" dateTime={selected.started_at}>
            {formatDateTime(selected.started_at, timezone, { dateStyle: 'medium', timeStyle: 'short' })}
          </time>
        )}
        {view.postmortem && candidates.length > 0 && (
          <Select value={compare || 'none'} onValueChange={v => setCompare(v === 'none' ? '' : v)}>
            <SelectTrigger aria-label={t('rounds.compare')} className="w-auto max-w-full sm:ms-auto">
              <SelectValue>{reference ? t('rounds.with', { round: name(reference) }) : t('rounds.compare')}</SelectValue>
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="none">{t('rounds.close')}</SelectItem>
              {candidates.map(item)}
            </SelectContent>
          </Select>
        )}
      </div>
      {reference && selected && (other.isPending
        ? <div role="status" aria-label={t('loading')}><Spinner /></div>
        : other.data?.postmortem
          ? <Comparison left={view} right={other.data} headings={[label(selected), label(reference, other.data.postmortem.status)]} />
          : <div className="flex items-center gap-2 text-sm text-bad" role="alert">{t('failed')}<Button size="sm" onClick={() => void other.refetch()}>{t('retry')}</Button></div>)}
    </div>
  );
}
