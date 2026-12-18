import { Sparkles, X } from 'lucide-react';
import { createContext, useContext, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { askAboutTrends, type TrendAttachment } from '../../lib/assistantDock';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Button, IconButton, Tooltip } from '../../ui';
import type { EChartProps } from '../../ui/chart/EChart';
import { maxFollowups } from '../assistant/a2ui/followup';
import { formatTime, formatUnit } from './common';

type Point = [number, number | null];
type Pick = TrendAttachment & { metric: string; range: [number, number]; caption: string };
interface TrendState {
  title: string;
  nodeId?: number;
  picks: Pick[];
  update: (next: Pick[]) => void;
}
const Context = createContext<TrendState | null>(null);

/** Selections are local to the current object until the reader explicitly opens the drawer. */
export function TrendScope({ title, nodeId, children }: { title: string; nodeId?: number; children: ReactNode }) {
  const [picks, update] = useState<Pick[]>([]);
  return <Context.Provider value={{ title, nodeId, picks, update }}>{children}</Context.Provider>;
}

export function useTrendBrush(metric: string, name: string, points: Point[], format: (v: number) => string,
  failures?: Point[]): EChartProps['timeSelection'] {
  const scope = useContext(Context);
  const { t } = useTranslation('telemetry');
  const zone = useTimezone();
  if (!scope || !points.length) return;
  const { nodeId, title, picks, update } = scope;
  const times = points.map(([at]) => at);
  const ranges = picks.filter(p => p.metric === metric && p.range[1] >= times[0] && p.range[0] <= times[times.length - 1]).map(p => p.range);
  return {
    categories: times,
    range: ranges.at(-1),
    ranges,
    onClear: () => update(picks.filter(p => p.metric !== metric)),
    onSelect(from, to, append) {
      const range: [number, number] = [from, to];
      const key = JSON.stringify([nodeId ?? 'overview', metric, from, to]);
      const retained = picks.filter(p => p.metric !== metric || (append && p.key !== key));
      if (append && retained.length < picks.length) return update(retained);
      if (retained.length >= maxFollowups) return;
      // Capture the displayed measurements now. Polling must not change an existing attachment.
      function summarize(series: Point[], formatter: (v: number) => string) {
        const window = series.filter(([time]) => time >= from && time <= to);
        const values = window.flatMap(([, v]) => v == null ? [] : [v]);
        if (!values.length) return t('traffic.empty');
        const last = window.at(-1)?.[1];
        return t('traffic.summary', { valid: values.length, count: window.length,
          low: formatter(Math.min(...values)), high: formatter(Math.max(...values)),
          last: last == null ? '—' : formatter(last) });
      }
      const caption = from === to ? formatTime(from, zone) : `${formatTime(from, zone, 'minute')} – ${formatTime(to, zone, 'minute')}`;
      const label = `${title} · ${name} · ${caption}`;
      const detail = [
        nodeId != null ? `#${nodeId}` : undefined,
        formatDateTime(from, zone) + (to === from ? '' : ' – ' + formatDateTime(to, zone)) + ' ' + (zone || Intl.DateTimeFormat().resolvedOptions().timeZone),
        summarize(points, format),
        failures && `${t('traffic.failures')} · ${summarize(failures, v => formatUnit(v, 'rps'))}`,
      ].filter(Boolean).join('\n');
      update([...retained, { key, range, metric, caption, label, detail }]);
    },
  };
}

export function TrendActions({ group }: { group: 'traffic' | 'resources' }) {
  const scope = useContext(Context);
  const { t } = useTranslation('telemetry');
  if (!scope || !scope.picks.length) return null;
  const { picks, update } = scope;
  const latest = picks[picks.length - 1];
  if ((group === 'resources') !== ['cpu_cores', 'memory_bytes'].includes(latest.metric)) return null;
  return (
    <div className="page-enter flex min-w-0 items-center gap-1 border-t border-line px-2 py-1">
      <Tooltip content={<span className="whitespace-pre-line">{picks.map(p => p.label).join('\n')}</span>}>
        <span tabIndex={0} className="min-w-0 flex-1 truncate text-xs tabular-nums text-muted">
          {picks.length === maxFollowups ? t('traffic.limit') : picks.length === 1 ? latest.caption : t('traffic.selected', { count: picks.length })}
        </span>
      </Tooltip>
      <Button size="sm" variant="ghost" onClick={() => {
        askAboutTrends(picks.map(({ key, label, detail }) => ({ key, label, detail })));
        update([]);
      }}><Sparkles size={13} aria-hidden />{t('ui:assistant.ask')}</Button>
      <IconButton label={t('traffic.removeRange')} onClick={() => update(picks.slice(0, -1))}><X size={14} aria-hidden /></IconButton>
    </div>
  );
}
