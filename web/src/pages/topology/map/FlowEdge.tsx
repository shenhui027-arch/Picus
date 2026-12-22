import { memo } from 'react';
import type { Edge, EdgeProps } from '@xyflow/react';
import { Pin } from 'lucide-react';
import type { EdgeSelection } from './edgeSelection';
import type { MapStatus } from './api';
import {
  buildFlowEdgeGeometry,
  estimateTextWidth,
  middleEllipsisToWidth,
  type FlowEdgeStyle,
  type FlowEdgeTone,
} from './visual';

const STUB_PILL_MAX_W = 84;
/** Room kept clear on each side of a pill so it never touches the cards the edge joins. */
const PILL_CLEARANCE = 10;

const pillWidthOf = (text: string) => Math.max(38, estimateTextWidth(text, 11) + 14);

/** The words an edge would like to show, longest first; later ones are what is left when room runs short. */
export function edgeLabelChoices(data: Pick<FlowEdgeData, 'aggregateCount' | 'errorLabel' | 'onPath' | 'label'>): string[] {
  if (data.aggregateCount && data.aggregateCount > 1) return [`×${data.aggregateCount}`];
  const rate = data.label?.split(' · ')[0];
  if (data.errorLabel) return data.onPath && data.label ? [`${data.label} · ${data.errorLabel}`, data.errorLabel] : [data.errorLabel];
  if (data.onPath && data.label) return rate && rate !== data.label ? [data.label, rate] : [data.label];
  return [];
}

/** The first choice that fits the straight run it sits on, or nothing. */
export function fitPill(choices: string[], span: number): { text: string; width: number } {
  for (const text of choices) {
    const width = pillWidthOf(text);
    if (width + PILL_CLEARANCE * 2 <= span) return { text, width };
  }
  return { text: '', width: 0 };
}

export type FlowEdgeData = {
  target?: ReturnType<NonNullable<EdgeSelection>>;
  points: { x: number; y: number }[];
  style: FlowEdgeStyle;
  tone?: FlowEdgeTone;
  strokeWidth: number;
  status: MapStatus;
  onPath?: boolean;
  label?: string;
  errorLabel?: string;
  aggregateCount?: number;
  stub?: {
    points: { x: number; y: number }[];
    labelAnchor: { x: number; y: number };
    targetLabel: string;
  };
};

/**
 * Flow-view edge primitive (§4.4):
 * - solid = synchronous call (trace/declared)
 * - long-dash (8 4) = asynchronous messaging
 * - dotted (2 4) + hollow arrow = TCP-only evidence
 * - dash-dot + pin = manual declaration
 * Long-span async/connection edges fold into a right-side stub + target pill by default and expand on hover/selection.
 * Labels appear only on active paths, warn/bad error edges, or aggregated collapsed bundles.
 */
export const FlowEdge = memo(function FlowEdge({ data }: EdgeProps<Edge<FlowEdgeData, 'flow'>>) {
  if (!data) return null;

  const picked = data.target?.['aria-pressed'];
  const isHollow = data.style === 'tcp';
  const pillStroke =
    data.status === 'bad'
      ? 'var(--color-bad)'
      : data.status === 'warn'
        ? 'var(--color-warn)'
        : data.onPath
          ? 'var(--color-accent-fg)'
          : 'var(--color-topo-card-line)';

  if (data.stub) {
    const { line, arrow } = buildFlowEdgeGeometry(data.stub.points);
    if (!line) return null;
    const stubText = middleEllipsisToWidth(data.stub.targetLabel, STUB_PILL_MAX_W - 12, 11, 500);
    const stubPillW = Math.min(STUB_PILL_MAX_W, Math.max(32, estimateTextWidth(stubText, 11) + 12));
    const pillH = 16;

    return (
      <g {...data.target} data-edge-stub="true">
        <path d={line} fill="none" stroke={picked ? 'var(--color-accent-fg)' : 'transparent'} strokeOpacity={0.24} strokeWidth={14} className="pointer-events-stroke" />
        <path d={line} className="flow-edge-path" style={{ strokeWidth: data.strokeWidth }} />
        {arrow && <path d={arrow} className={isHollow ? 'flow-edge-arrow-hollow' : 'flow-edge-arrow'} />}
        <g transform={`translate(${data.stub.labelAnchor.x},${data.stub.labelAnchor.y})`}>
          <rect
            x={0}
            y={-pillH / 2}
            width={stubPillW}
            height={pillH}
            rx={8}
            fill="var(--color-panel)"
            stroke={pillStroke}
            strokeWidth={1}
            style={{ pointerEvents: 'all' }}
          />
          <text
            x={stubPillW / 2}
            y={0}
            textAnchor="middle"
            dominantBaseline="central"
            fontSize={11}
            fontWeight={500}
            fontFamily="var(--font-sans)"
            className="pointer-events-none"
            fill={data.status === 'bad' ? 'var(--color-bad-text)' : data.status === 'warn' ? 'var(--color-warn)' : 'var(--color-muted)'}
          >
            {stubText}
          </text>
        </g>
      </g>
    );
  }

  const { line, arrow, mid, midSpan } = buildFlowEdgeGeometry(data.points);
  if (!line) return null;

  const { text: pillText, width: pillWidth } = fitPill(edgeLabelChoices(data), midSpan);
  // A troubled edge too short for any words still marks itself with a dot.
  const showDot = !pillText && data.status !== 'ok' && Boolean(data.errorLabel);

  return (
    <g {...data.target}>
      <path d={line} fill="none" stroke={picked ? 'var(--color-accent-fg)' : 'transparent'} strokeOpacity={0.24} strokeWidth={14} className="pointer-events-stroke" />
      <path d={line} className="flow-edge-path" style={{ strokeWidth: data.strokeWidth }} />
      {data.onPath && (
        <>
          <path d={line} pathLength={1} className="flow-edge-draw" style={{ strokeWidth: Math.max(2, data.strokeWidth) }} />
          <path d={line} className="flow-edge-stream" />
        </>
      )}
      {arrow && <path d={arrow} className={isHollow ? 'flow-edge-arrow-hollow' : 'flow-edge-arrow'} />}
      {data.style === 'manual' && !pillText && (
        <g transform={`translate(${mid.x},${mid.y})`} className="pointer-events-none">
          <circle r={8} fill="var(--color-panel)" stroke="var(--color-accent-fg)" strokeWidth={1} />
          <Pin x={-4.5} y={-4.5} width={9} height={9} strokeWidth={2.2} className="text-accent-fg" />
        </g>
      )}
      {showDot && (
        <circle cx={mid.x} cy={mid.y} r={3.5} className="pointer-events-none" fill={data.status === 'bad' ? 'var(--color-bad)' : 'var(--color-warn)'} stroke="var(--color-panel)" strokeWidth={1.5} />
      )}
      {pillText && (
        <g transform={`translate(${mid.x},${mid.y})`} className="pointer-events-none">
          <rect
            x={-pillWidth / 2}
            y={-9}
            width={pillWidth}
            height={18}
            rx={9}
            fill="var(--color-panel)"
            stroke={pillStroke}
            strokeWidth={1}
          />
          <text
            textAnchor="middle"
            dominantBaseline="central"
            fontSize={11}
            fontWeight={data.errorLabel ? 600 : 500}
            fontFamily="var(--font-mono)"
            fill={data.status === 'bad' ? 'var(--color-bad-text)' : data.status === 'warn' ? 'var(--color-warn)' : 'var(--color-fg)'}
          >
            {pillText}
          </text>
        </g>
      )}
    </g>
  );
});
