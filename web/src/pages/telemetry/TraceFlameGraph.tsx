import { ChevronRight, PanelRightOpen } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../ui";
import { waterfallRows, type TraceWaterfallSpan } from "./TraceWaterfall";

const ROW = 22;
/** Below this width a bar keeps its colour but drops its words; below a fifth of a pixel it is not drawn. */
const LABEL_MIN_PX = 44;
const DRAW_MIN_PX = 0.2;

interface Bar<T> {
  key: string;
  span: T;
  depth: number;
  /** Index of the parent bar, -1 for a root: the zoom's way back up. */
  parent: number;
}

/**
 * The trace as a flame graph laid along time: the root on top, each call under its caller, a bar's
 * width its duration. Clicking a bar zooms to it (its callers stay as the full-width rows above),
 * the trail above goes back up, and a double click opens the span. The waterfall reads one call at
 * a time; this reads where the time went at a glance.
 */
export function TraceFlameGraph<T extends TraceWaterfallSpan>({
  spans,
  startTime,
  totalDurationMs,
  serviceColorMap,
  highlightedService = null,
  criticalPathIds = null,
  selectedSpanId = null,
  selfTimes,
  formatSpanDuration,
  onSelectSpan,
}: {
  spans: T[];
  startTime: number;
  totalDurationMs: number;
  serviceColorMap: Map<string, string>;
  highlightedService?: string | null;
  criticalPathIds?: Set<string> | null;
  selectedSpanId?: string | null;
  selfTimes: Map<string, number>;
  formatSpanDuration: (ms: number) => string;
  onSelectSpan: (span: T) => void;
}) {
  const { t } = useTranslation("telemetry");
  const host = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  const [focus, setFocus] = useState(-1);
  // One tooltip for the whole graph: a trace can hold thousands of spans.
  const [hover, setHover] = useState<{
    index: number;
    x: number;
    y: number;
  } | null>(null);
  const point = (index: number, clientX: number, clientY: number) => {
    const rect = host.current?.getBoundingClientRect();
    if (rect)
      setHover({ index, x: clientX - rect.left, y: clientY - rect.top });
  };
  // The bars are memoised and their events delegated to the tree, so hovering redraws only the tooltip.
  const latest = useRef({ formatSpanDuration, onSelectSpan });
  latest.current = { formatSpanDuration, onSelectSpan };
  const barAt = (target: EventTarget) => {
    const element = (target as HTMLElement).closest<HTMLElement>("[data-bar]");
    return element ? Number(element.dataset.bar) : -1;
  };

  useEffect(() => {
    const element = host.current;
    if (!element) return;
    const observer = new ResizeObserver(() => setWidth(element.clientWidth));
    observer.observe(element);
    setWidth(element.clientWidth);
    return () => observer.disconnect();
  }, []);

  const bars = useMemo(() => {
    const rows = waterfallRows(spans);
    const out: Bar<T>[] = [];
    const lastAtDepth: number[] = [];
    for (const row of rows) {
      const parent = row.depth > 0 ? (lastAtDepth[row.depth - 1] ?? -1) : -1;
      lastAtDepth[row.depth] = out.length;
      lastAtDepth.length = row.depth + 1;
      out.push({ key: row.key, span: row.span, depth: row.depth, parent });
    }
    return out;
  }, [spans]);

  // A new trace starts from the whole.
  useEffect(() => setFocus(-1), [spans]);

  const focused = focus >= 0 ? bars[focus] : undefined;
  const viewStart = focused ? focused.span.start : startTime;
  const viewMs = Math.max(
    focused ? focused.span.duration_ms : totalDurationMs,
    0.001,
  );
  const depth = bars.reduce((max, bar) => Math.max(max, bar.depth), 0) + 1;
  const trail = useMemo(() => {
    const out: number[] = [];
    for (let at = focus; at >= 0; at = bars[at].parent) out.unshift(at);
    return out;
  }, [bars, focus]);
  const onTrail = useMemo(() => new Set(trail), [trail]);
  // Zoomed, the graph holds the focused call, everything under it, and its callers above it.
  const subtreeEnd = useMemo(() => {
    if (focus < 0) return bars.length;
    let end = focus + 1;
    while (end < bars.length && bars[end].depth > bars[focus].depth) end += 1;
    return end;
  }, [bars, focus]);

  const ticks = [0, 0.25, 0.5, 0.75, 1];

  const drawn = useMemo(
    () =>
      bars.map((bar, index) => {
        const { span } = bar;
        if (
          focus >= 0 &&
          !onTrail.has(index) &&
          (index < focus || index >= subtreeEnd)
        )
          return null;
        const left = ((span.start - viewStart) / viewMs) * 100;
        const right = left + (span.duration_ms / viewMs) * 100;
        // Outside the zoomed span, or too thin to see: not drawn.
        if (right <= 0 || left >= 100) return null;
        const clampedLeft = Math.max(0, left);
        const clampedWidth = Math.min(100, right) - clampedLeft;
        const px = (clampedWidth / 100) * width;
        if (width > 0 && px < DRAW_MIN_PX) return null;
        const failed = span.status === "error";
        const dimmed =
          (highlightedService !== null &&
            span.service !== highlightedService) ||
          (criticalPathIds !== null && !criticalPathIds.has(span.span_id));
        const colour =
          serviceColorMap.get(span.service || "default") ?? "bg-series-1";
        return (
          <button
            key={bar.key}
            type="button"
            role="treeitem"
            aria-level={bar.depth + 1}
            aria-selected={span.span_id === selectedSpanId}
            aria-label={`${span.service} · ${span.name} · ${latest.current.formatSpanDuration(span.duration_ms)}`}
            data-bar={index}
            className={`scatter-in motion-base absolute flex items-center overflow-hidden rounded-[3px] px-1.5 text-left text-[11px] font-medium leading-none text-bg outline-offset-1 transition-[left,width,opacity] hover:brightness-110 ${colour} ${
              dimmed ? "opacity-25" : "opacity-90 hover:opacity-100"
            } ${failed ? "ring-2 ring-inset ring-bad" : ""} ${span.span_id === selectedSpanId ? "outline outline-2 outline-fg" : ""}`}
            style={{
              top: bar.depth * ROW + 1,
              height: ROW - 2,
              left: `${clampedLeft}%`,
              width: `max(${clampedWidth}%, 1px)`,
              ["--d" as string]: `${Math.min(bar.depth, 12) * 30}ms`,
            }}
          >
            {px >= LABEL_MIN_PX && (
              <span className="truncate">
                {span.name}
                <span className="ml-1.5 font-normal opacity-75">
                  {latest.current.formatSpanDuration(span.duration_ms)}
                </span>
              </span>
            )}
          </button>
        );
      }),
    [
      bars,
      focus,
      onTrail,
      subtreeEnd,
      viewStart,
      viewMs,
      width,
      highlightedService,
      criticalPathIds,
      selectedSpanId,
      serviceColorMap,
    ],
  );

  return (
    <div className="flex flex-col gap-2">
      <div className="flex min-h-7 flex-wrap items-center gap-1 text-xs">
        <button
          type="button"
          onClick={() => setFocus(-1)}
          disabled={focus < 0}
          className="motion-fast rounded px-1.5 py-0.5 font-medium text-muted transition-colors enabled:hover:bg-panel-2 enabled:hover:text-fg disabled:text-fg"
        >
          {t("traces.flame.whole")}
        </button>
        {trail.map((at) => (
          <span
            key={bars[at].key}
            className="ui-reveal inline-flex min-w-0 items-center gap-1"
          >
            <ChevronRight size={12} aria-hidden className="shrink-0 text-dim" />
            <button
              type="button"
              onClick={() => setFocus(at)}
              disabled={at === focus}
              className="motion-fast max-w-56 truncate rounded px-1.5 py-0.5 font-mono text-muted transition-colors enabled:hover:bg-panel-2 enabled:hover:text-fg disabled:text-fg"
            >
              {bars[at].span.service} · {bars[at].span.name}
            </button>
          </span>
        ))}
        {focused && (
          <Button
            size="sm"
            variant="ghost"
            className="ml-auto"
            onClick={() => onSelectSpan(focused.span)}
          >
            <PanelRightOpen size={13} aria-hidden />
            {t("traces.flame.details")}
          </Button>
        )}
      </div>

      <div ref={host} className="relative">
        <div
          aria-hidden
          className="relative h-5 text-[10px] tabular-nums text-dim"
        >
          {ticks.map((share) => (
            <span
              key={share}
              className="absolute top-0"
              style={
                share === 1
                  ? { right: 0 }
                  : {
                      left: `${share * 100}%`,
                      transform: share === 0 ? undefined : "translateX(-50%)",
                    }
              }
            >
              {formatSpanDuration(viewStart - startTime + share * viewMs)}
            </span>
          ))}
        </div>
        <div
          role="tree"
          aria-label={t("traces.flame.label")}
          className="ui-scroll relative max-h-[240px] overflow-y-auto overflow-x-hidden rounded-md border border-panel-2 bg-bg/40"
          onClick={(event) => {
            const index = barAt(event.target);
            if (index >= 0)
              setFocus(index === focus ? bars[index].parent : index);
          }}
          onDoubleClick={(event) => {
            const index = barAt(event.target);
            if (index >= 0) onSelectSpan(bars[index].span);
          }}
          onMouseMove={(event) => {
            const index = barAt(event.target);
            if (index >= 0) point(index, event.clientX, event.clientY);
            else setHover(null);
          }}
          onMouseLeave={() => setHover(null)}
          onFocus={(event) => {
            const index = barAt(event.target);
            if (index < 0) return;
            const rect = (event.target as HTMLElement).getBoundingClientRect();
            point(index, rect.left + rect.width / 2, rect.top);
          }}
          onBlur={() => setHover(null)}
          onKeyDown={(event) => {
            if (event.key === "Escape" && focus >= 0) {
              event.stopPropagation();
              setFocus(bars[focus].parent);
            }
          }}
        >
          <div className="relative" style={{ height: depth * ROW + 2 }}>
            {ticks.slice(1, -1).map((share) => (
              <span
                key={share}
                aria-hidden
                className="absolute inset-y-0 w-px bg-panel-2"
                style={{ left: `${share * 100}%` }}
              />
            ))}
            {drawn}
          </div>
        </div>
        {hover &&
          bars[hover.index] &&
          (() => {
            const { span } = bars[hover.index];
            const self = selfTimes.get(span.span_id) ?? span.duration_ms;
            const share =
              totalDurationMs > 0
                ? (span.duration_ms / totalDurationMs) * 100
                : 0;
            const flip = hover.x > width * 0.6;
            return (
              <div
                role="tooltip"
                className="pointer-events-none absolute z-20 flex max-w-[min(420px,90%)] flex-col gap-0.5 rounded-md border border-line-strong bg-panel px-2.5 py-1.5 text-xs shadow-lg shadow-black/30"
                style={{
                  left: hover.x,
                  top: hover.y - 10,
                  transform: `translate(${flip ? "calc(-100% + 12px)" : "-12px"}, -100%)`,
                }}
              >
                <span className="truncate font-mono font-semibold text-fg">
                  {span.service} · {span.name}
                </span>
                <span className="tabular-nums text-muted">
                  {t("traces.flame.total")}{" "}
                  {formatSpanDuration(span.duration_ms)} ·{" "}
                  {t("traces.flame.self")} {formatSpanDuration(self)} ·{" "}
                  {t("traces.flame.share", {
                    pct: share < 0.1 ? "<0.1" : share.toFixed(1),
                  })}
                </span>
                {span.status === "error" && (
                  <span className="text-bad-text">
                    {span.status_message || t("traces.detail.defaultFailure")}
                  </span>
                )}
              </div>
            );
          })()}
      </div>
    </div>
  );
}
