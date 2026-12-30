import { formatDateTime } from '../../lib/format';
import type { ChartTheme } from './theme';
import { areaLinearGradient, hexWithAlpha } from './chartUtils';
import { chartWindow, formatScaledValue, formatUnitLabel } from './metricFormat';
import type { ChartBlockData } from './chartData';
import { chartSampling, SAMPLING_NOTE_HEIGHT } from './seriesSampling';
import { classifySeries, pickScale, type ReportChartTheme, type ValueScale } from './reportChartTheme';
import {
  type ChartAnnotation,
  type ChartBlockDataExt,
  type CompiledChartOption,
  type ChartCompileLabels,
  NARROW_CHART_WIDTH,
  type CompileChartOpts,
  safeRichText,
  labelVisualLength,
  middleEllipsis,
  resolveReportTheme,
  formatTimePoint,
  formatWindowSpan,
  baseTooltip,
  resolveThreshold,
  valueAxisInterval,
  resolveQueryWindow,
  computeNiceAxisMin,
  resolveLineSeriesVisuals,
  resolveThresholdLabel,
} from './chartOptionUtils';

function buildClusteredEventMarkLines(
  annotations: ChartAnnotation[],
  spanMs: number,
  rt: ReportChartTheme,
  plotWidth: number,
  winStart: number,
  labels?: ChartCompileLabels,
): Record<string, unknown>[] {
  const sorted = annotations.filter(a => a.at >= winStart && a.at <= winStart + spanMs).sort((a, b) => a.at - b.at);
  // Reserve an independent event rail above the incident window and the peak. Group labels by
  // their projected pixel footprint, keeping original event times in the linked timeline.
  const marker = (anchor: ChartAnnotation, count: number) => {
    const name = anchor.label || anchor.kind || '';
    const rawText = count > 1 ? (labels?.eventsCount?.(count) ?? `${count} events`)
      : name === 'recovered' ? labels?.recovered ?? name : name;
    const text = labelVisualLength(rawText) > 22 ? middleEllipsis(rawText, 16) : rawText;
    const x = spanMs > 0 ? (anchor.at - winStart) / spanMs * plotWidth : plotWidth / 2;
    const width = Math.ceil(labelVisualLength(text) * rt.fontSize.annotation * 0.62) + 8;
    const align = x > plotWidth - width / 2 ? 'right' : x < width / 2 ? 'left' : 'center';
    const left = x - (align === 'left' ? 0 : align === 'right' ? width : width / 2);
    return { anchor, count, text, align, left, right: left + width };
  };
  const groups: ReturnType<typeof marker>[] = [];
  for (const event of sorted) {
    let next = marker(event, 1);
    while (groups.length && groups[groups.length - 1].right >= next.left) {
      const prior = groups.pop()!;
      next = marker(prior.anchor, prior.count + next.count);
    }
    groups.push(next);
  }
  return groups.map(({ anchor, text, align }) => {
    return {
      xAxis: anchor.at,
      lineStyle: { color: rt.colors.muted, width: 1, type: 'solid' as const },
      label: {
        show: Boolean(text),
        rotate: 0,
        position: 'end' as const,
        align,
        distance: rt.fontSize.annotation + 12,
        formatter: () => safeRichText(text),
        color: rt.colors.muted,
        fontFamily: rt.fontFamily,
        fontSize: rt.fontSize.annotation,
      },
    };
  });
}

export function buildLineOrAreaOption(
  rawData: ChartBlockData,
  filled: boolean,
  theme: ChartTheme | ReportChartTheme,
  opts: CompileChartOpts,
): CompiledChartOption | null {
  const data = rawData as ChartBlockDataExt;
  const rt = resolveReportTheme(theme, opts.mode, opts.exportMode);
  const isStatic = rt.mode === 'print-a4' || rt.mode === 'slide-16x9';
  const isSlide = rt.mode === 'slide-16x9';
  const { timezone, compact, narrow, hiddenSeries, externalLegend, showPeakMarker = true, labels } = opts;

  const series = data.series ?? [];
  const visuals = resolveLineSeriesVisuals(data, rt, rt.mode);
  const timestamps: number[] = [];
  const validValues: number[] = [];

  series.forEach(s => {
    for (const [ts, v] of s.points) {
      if (Number.isFinite(ts)) timestamps.push(ts);
      if (v !== null && Number.isFinite(v)) validValues.push(v);
    }
  });

  // Handle completely empty observation window gracefully (§3.6 special data: empty)
  if (series.length === 0 || validValues.length === 0 || timestamps.length === 0) {
    const window = chartWindow(data.window);
    const winText = window ? formatWindowSpan(window[0], window[1], timezone) : '';
    const headline = winText
      ? (labels?.noSamplesInWindow ? labels.noSamplesInWindow(winText) : `No samples in ${winText}`)
      : (labels?.noData ?? 'No observation data');
    return {
      height: 48,
      summaryText: '0 samples',
      option: {},
      degraded: {
        shape: 'empty',
        headline,
        sampleCount: 0,
        window,
      },
    };
  }

  const pointMinT = Math.min(...timestamps);
  const pointMaxT = Math.max(...timestamps);
  const [winStart, winEnd] = resolveQueryWindow(data, pointMinT, pointMaxT);
  const spanMs = Math.max(1, winEnd - winStart);
  const unit = data.unit || series[0]?.unit;
  const thresholdVal = resolveThreshold(data);

  const sampling = chartSampling(data);
  const seriesShapes = sampling.series.map(classifySeries);

  const hasAxis0 = visuals.some(v => v.axis === 0);
  const hasAxis1 = Boolean(data.axis_units && visuals.some(v => v.axis === 1));
  const panelAxes: (0 | 1)[] = hasAxis0 && hasAxis1 ? [0, 1] : [hasAxis1 && !hasAxis0 ? 1 : 0];
  const isSinglePanel = panelAxes.length === 1;

  // Single-panel degraded checks: zero & flat replace the big coordinate system (§3.6)
  if (isSinglePanel && !sampling.notice && opts.selectedAt === undefined) {
    const primaryName = series.length === 1 ? visuals[0]?.name : undefined;
    const totalSamples = visuals.reduce((acc, v) => acc + v.validCount, 0);
    const primaryUnit = visuals[0]?.unit || unit;

    if (seriesShapes.every(sh => sh === 'zero')) {
      const headline = labels?.allZero
        ? labels.allZero(primaryName, totalSamples)
        : primaryName
          ? `${primaryName} stayed at 0 (${totalSamples} samples)`
          : `Stayed at 0 (${totalSamples} samples)`;
      return {
        height: 48,
        summaryText: `${series.length} series, all zero (${totalSamples} samples)`,
        option: {},
        degraded: {
          shape: 'zero',
          headline,
          sampleCount: totalSamples,
          seriesName: primaryName,
          unit: primaryUnit,
          lastValue: 0,
          minValue: 0,
          maxValue: 0,
          window: [winStart, winEnd],
          color: visuals[0]?.color,
        },
      };
    }

    const thresholdCrossed =
      thresholdVal !== null && validValues.some(v => v > thresholdVal);
    if (!thresholdCrossed && seriesShapes.every(sh => sh === 'flat')) {
      const minV = Math.min(...validValues);
      const maxV = Math.max(...validValues);
      const scale = pickScale(validValues, primaryUnit ?? '');
      const rangeStr = `${formatScaledValue(minV, scale, false)}~${formatScaledValue(maxV, scale, true)}`;
      const headline = labels?.stableRange
        ? labels.stableRange(primaryName, rangeStr)
        : primaryName
          ? `${primaryName} steady at ${rangeStr}`
          : `Steady at ${rangeStr}`;
      return {
        height: 56,
        summaryText: `${series.length} series, flat ${rangeStr}`,
        option: {},
        degraded: {
          shape: 'flat',
          headline,
          sampleCount: totalSamples,
          seriesName: primaryName,
          unit: primaryUnit,
          minValue: minV,
          maxValue: maxV,
          lastValue: visuals[0]?.lastValue ?? undefined,
          points: series[0]?.points,
          window: [winStart, winEnd],
          color: visuals[0]?.color,
        },
      };
    }
  }

  const allSparseSingle = isSinglePanel && seriesShapes.every(sh => sh === 'sparse');
  const scaleByAxis = new Map<0 | 1, ValueScale>();
  const bounds = new Map<0 | 1, { min?: number; max?: number; span: number }>();
  for (const axisId of panelAxes) {
    const axisVals: number[] = [];
    series.forEach((s, idx) => {
      if ((visuals[idx]?.axis ?? 0) !== axisId) return;
      for (const [, v] of s.points) {
        if (v !== null && Number.isFinite(v)) axisVals.push(v);
      }
    });
    if (axisId === 0 && thresholdVal !== null) axisVals.push(thresholdVal);
    const axisUnit = data.axis_units ? data.axis_units[axisId] : (visuals.find(v => v.axis === axisId)?.unit || unit || '');
    scaleByAxis.set(axisId, pickScale(axisVals, axisUnit ?? ''));
    const fixed = data.scale === 'percent_fixed';
    const allZero = axisVals.length > 0 && axisVals.every(v => v === 0);
    const min = computeNiceAxisMin(axisVals, axisUnit, fixed);
    const max = fixed ? (axisUnit === 'ratio' ? 1 : 100)
      : allZero && (axisUnit === 'ratio' || axisUnit === '%') ? (axisUnit === 'ratio' ? 0.01 : 1) : undefined;
    // Auto axes can grow to the next tick. Allow one extra interval when estimating label separation.
    const span = (max ?? Math.max(0, ...axisVals)) - (min ?? Math.min(0, ...axisVals));
    bounds.set(axisId, { min, max, span: max === undefined ? span * (1 + 1 / rt.axis.tickCount) : span });
  }

  const primaryScale = scaleByAxis.get(panelAxes[0])!;
  const baseHeight = isSinglePanel ? (compact ? 200 : 236) : (compact ? 260 : 300);
  const hasEvents = data.annotations?.length || (data.highlight?.start != null && data.highlight.end == null);
  const topPad = hasEvents ? 2 * rt.fontSize.annotation + 20 : 28;
  const axisPad = 24;
  const panelGap = 36;
  const topFraction = 0.44;
  const plotHeight = (opts.height ?? baseHeight) - topPad - axisPad - rt.fontSize.tick - 12;
  const canLabel = !narrow && !allSparseSingle && rt.line.endLabel && series.length <= 4;
  const labelTexts = canLabel ? visuals.map(v => {
    const name = middleEllipsis(v.name, 14);
    const scale = scaleByAxis.get(v.axis) ?? primaryScale;
    return v.lastValue === null ? name : `${name} ${formatScaledValue(v.lastValue, scale, true)}`;
  }) : [];
  const gutter = Math.max(isSlide ? 140 : 112, ...labelTexts.map(text => Math.ceil(labelVisualLength(text) * rt.fontSize.label * 0.6) + 14));
  // A legend keeps the names and values accessible when adjacent endpoints cannot fit one text row.
  // Check all series, including hidden ones, so toggling the legend never removes it.
  const useEndLabel = canLabel && gutter <= 220 && (!opts.width || opts.width - gutter >= NARROW_CHART_WIDTH - rt.grid.right)
    && panelAxes.every(axis => {
      const values = visuals.filter(v => v.axis === axis).map(v => v.lastValue);
      if (values.length < 2) return true;
      const sorted = values.filter(v => v !== null).sort((a, b) => a - b);
      if (sorted.length !== values.length) return false;
      const height = isSinglePanel ? plotHeight : (plotHeight - panelGap) * topFraction;
      const span = bounds.get(axis)!.span;
      return span > 0 && sorted.every((value, i) => !i || (value - sorted[i - 1]) * height >= span * (rt.fontSize.label + 4));
    });
  const showBottomLegend = !allSparseSingle && !useEndLabel && !externalLegend && series.length > 1;
  const selected: Record<string, boolean> = {};
  if (hiddenSeries && hiddenSeries.size > 0) {
    for (const v of visuals) {
      selected[v.name] = !hiddenSeries.has(v.name);
    }
  }

  // Peak marker eligibility: only when peak >= 1.5 * median and series is normal
  const peakSeriesIndexByAxis = new Map<0 | 1, number>();
  if (showPeakMarker && !allSparseSingle) {
    for (const axisId of panelAxes) {
      let bestIdx = -1;
      let bestVal = -Infinity;
      visuals.forEach((v, idx) => {
        if (v.axis !== axisId) return;
        if (seriesShapes[idx] !== 'normal') return;
        if (v.maxValue === null || v.maxAt === null || v.maxValue <= 0) return;
        if (v.minValue !== null && v.maxValue <= v.minValue) return;
        const median = v.medianValue ?? 0;
        if (median > 0 && v.maxValue < median * 1.5) return;
        if (v.maxValue > bestVal) {
          bestVal = v.maxValue;
          bestIdx = idx;
        }
      });
      if (bestIdx >= 0) peakSeriesIndexByAxis.set(axisId, bestIdx);
    }
  }

  const hlStart = typeof data.highlight?.start === 'number' ? data.highlight.start : null;
  const hlEnd = typeof data.highlight?.end === 'number' ? data.highlight.end : null;
  const annotations = (data.annotations ?? []).map(event => ({
    ...event, at: typeof event.at === 'string' ? Date.parse(event.at) : event.at,
  }));
  if (hlStart !== null && hlEnd === null) {
    annotations.push({ at: hlStart, kind: 'alert', label: data.highlight?.text });
  }
  const rightPad = useEndLabel ? gutter : rt.grid.right;
  const plotWidth = Math.max(80, (opts.width || (narrow ? 300 : 480)) - rightPad - 64);
  const eventMarkLines = buildClusteredEventMarkLines(annotations, spanMs, rt, plotWidth, winStart, labels);
  if (!isStatic && opts.selectedAt !== undefined && opts.selectedAt >= winStart && opts.selectedAt <= winEnd) {
    eventMarkLines.push({
      xAxis: opts.selectedAt, lineStyle: { color: rt.colors.text, width: 1.5, type: 'dashed' }, label: { show: false },
    });
  }

  const coverageAreas: [Record<string, unknown>, Record<string, unknown>][] = [];
  if (pointMinT - winStart > spanMs * 0.15) {
    coverageAreas.push([
      { xAxis: winStart, name: labels?.noData ?? 'No data' },
      { xAxis: pointMinT },
    ]);
  }
  if (winEnd - pointMaxT > spanMs * 0.15) {
    coverageAreas.push([
      { xAxis: pointMaxT, name: labels?.noData ?? 'No data' },
      { xAxis: winEnd },
    ]);
  }

  const noteHeight = opts.exportMode && !isSlide && sampling.notice ? SAMPLING_NOTE_HEIGHT : 0;
  const totalHeight = baseHeight + (showBottomLegend ? 28 : 0) + noteHeight;
  const grids = isSinglePanel
    ? [
        {
          top: topPad,
          right: rightPad,
          bottom: showBottomLegend ? 50 : axisPad,
          left: isSlide ? 12 : rt.grid.left,
          outerBoundsMode: 'same',
          outerBoundsContain: 'axisLabel',
        },
      ]
    : (() => {
        const bottomPad = showBottomLegend ? 54 : rt.grid.bottom;
        const availH = Math.max(40, (opts.height ?? totalHeight) - noteHeight - topPad - bottomPad - panelGap);
        const h0 = Math.round(availH * topFraction);
        const h1 = availH - h0;
        const fixedLeft = isSlide ? 62 : 56;
        return [
          { top: topPad, height: h0, left: fixedLeft, right: rightPad },
          { top: topPad + h0 + panelGap, height: h1, left: fixedLeft, right: rightPad },
        ];
      })();

  const indexed = data.time_x === false;
  const xAxes = panelAxes.map((_, pIdx) => {
    const isBottom = pIdx === panelAxes.length - 1;
    return {
      type: indexed ? 'value' as const : 'time' as const,
      gridIndex: pIdx,
      min: winStart,
      max: winEnd,
      boundaryGap: false,
      splitNumber: narrow ? 3 : isSlide ? 5 : 6,
      minInterval: indexed ? 1 : spanMs > 5 * 60_000 && spanMs <= 24 * 3_600_000 ? 60_000 : undefined,
      axisLine: { show: true, lineStyle: { color: rt.colors.axis, width: isSlide ? 1.5 : 1 } },
      axisTick: { show: isBottom, length: isSlide ? 6 : 4, lineStyle: { color: rt.colors.axis } },
      splitLine: { show: false },
      axisLabel: {
        show: isBottom,
        color: rt.colors.muted,
        fontFamily: rt.fontFamily,
        fontSize: rt.fontSize.tick,
        hideOverlap: true,
        formatter: (val: number, index?: number) =>
          indexed ? String(val + 1) : safeRichText(formatTimePoint(val, timezone, spanMs, index === 0)),
      },
    };
  });

  const yAxes = panelAxes.map((axisId, pIdx) => {
    const scale = scaleByAxis.get(axisId)!;
    const axisUnit = data.axis_units ? data.axis_units[axisId] : (visuals.find(v => v.axis === axisId)?.unit || unit);
    const { min, max } = bounds.get(axisId)!;

    return {
      type: 'value' as const,
      gridIndex: pIdx,
      min,
      max,
      name: scale.unit || undefined,
      nameLocation: 'end' as const,
      nameGap: 10,
      nameTextStyle: {
        color: rt.colors.muted,
        fontFamily: rt.fontFamily,
        fontSize: rt.fontSize.tick,
        align: 'left' as const,
      },
      splitNumber: narrow ? 3 : rt.axis.tickCount,
      // Never request finer ticks than the axis labels can distinguish (e.g. up = 0/1).
      minInterval: Math.max(valueAxisInterval(axisUnit) ?? 0, scale.divisor / 10 ** scale.digits),
      axisLine: { show: false },
      axisTick: { show: false },
      splitLine: {
        show: rt.axis.showSplitLines === 'y',
        lineStyle: {
          color: rt.colors.grid,
          type: 'solid' as const,
          width: rt.mode === 'print-a4' ? 0.67 : 1,
        },
      },
      axisLabel: {
        color: rt.colors.muted,
        fontFamily: rt.fontFamily,
        fontSize: rt.fontSize.tick,
        formatter: (val: number) => safeRichText(formatScaledValue(val, scale, false)),
      },
    };
  });

  const visualMaps: Record<string, unknown>[] = [];
  const echartsSeries = series.map((s, idx) => {
    const vis = visuals[idx];
    const panelIdx = panelAxes.indexOf(vis.axis);
    const safePanelIdx = panelIdx >= 0 ? panelIdx : 0;
    const scale = scaleByAxis.get(vis.axis) ?? primaryScale;
    const shape = seriesShapes[idx];
    const isSparse = shape === 'sparse';
    const isFirstOnPanel = series.findIndex((_, i) => visuals[i].axis === vis.axis) === idx;
    const isPrimaryChartSeries = idx === 0;

    // Only turn over-threshold segments red on axis 0
    const hasOverThreshold =
      vis.axis === 0 &&
      thresholdVal !== null &&
      s.points.some(([, v]) => typeof v === 'number' && Number.isFinite(v) && v > thresholdVal);
    const useThresholdVisualMap = hasOverThreshold && thresholdVal !== null && !isSparse;
    if (useThresholdVisualMap && thresholdVal !== null) {
      const hiRaw = Math.max(vis.maxValue ?? thresholdVal, thresholdVal);
      const loRaw = Math.min(vis.minValue ?? thresholdVal, thresholdVal);
      const spanPad = Math.max(1e-6, (hiRaw - loRaw) * 0.05, Math.abs(thresholdVal) * 0.05);
      visualMaps.push({
        show: false,
        type: 'piecewise',
        dimension: 1,
        seriesIndex: idx,
        outOfRange: { color: vis.color },
        // Both pieces are closed finite intervals: ECharts builds the line gradient from finite
        // piece edges and throws when every piece is open-ended (#496).
        pieces: [
          { gte: loRaw - spanPad, lte: thresholdVal, color: vis.color },
          { gt: thresholdVal, lte: hiRaw + spanPad, color: rt.colors.bad },
        ],
      });
    }

    const markLineData: Record<string, unknown>[] = [];
    if (isPrimaryChartSeries && thresholdVal !== null) {
      const thrColor = rt.colors.warn;
      markLineData.push({
        yAxis: thresholdVal,
        lineStyle: { color: thrColor, type: [4, 3], width: isSlide ? 1.5 : 1 },
        label: {
          show: true,
          formatter: () => safeRichText(resolveThresholdLabel(formatScaledValue(thresholdVal, scale, true), labels)),
          color: thrColor,
          fontFamily: rt.fontFamily,
          fontSize: rt.fontSize.annotation,
          position: 'insideEndTop' as const,
        },
      });
    }
    if (isFirstOnPanel && eventMarkLines.length > 0) {
      markLineData.push(...(isPrimaryChartSeries ? eventMarkLines : eventMarkLines.map(line => ({ ...line, label: { show: false } }))));
    }
    const markLine = markLineData.length > 0 ? { silent: true, symbol: 'none', data: markLineData } : undefined;

    const markAreaData: [Record<string, unknown>, Record<string, unknown>][] = [];
    if (isFirstOnPanel && hlStart !== null && hlEnd !== null) {
      const hlMidRatio = spanMs > 0 ? ((hlStart + hlEnd) / 2 - winStart) / spanMs : 0.5;
      const hlAlign: 'left' | 'center' | 'right' = hlMidRatio > 0.78 ? 'right' : hlMidRatio < 0.22 ? 'left' : 'center';
      markAreaData.push([
        {
          xAxis: hlStart,
          name: labels?.incidentWindow ?? 'Incident',
          itemStyle: { color: rt.colors.bad, opacity: isSlide ? 0.08 : 0.06, borderWidth: 0 },
          label: {
            show: isPrimaryChartSeries,
            position: 'top' as const,
            distance: 4,
            align: hlAlign,
            color: rt.colors.bad,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.annotation,
          },
        },
        { xAxis: hlEnd },
      ]);
    }
    if (isFirstOnPanel && coverageAreas.length > 0) {
      for (const [startArea, endArea] of coverageAreas) {
        markAreaData.push([
          {
            ...startArea,
            itemStyle: { color: rt.colors.neutral, opacity: 0.05, borderWidth: 0 },
            label: {
              show: isPrimaryChartSeries,
              position: 'inside' as const,
              color: rt.colors.muted,
              fontFamily: rt.fontFamily,
              fontSize: rt.fontSize.annotation,
            },
          },
          endArea,
        ]);
      }
    }
    const markArea = markAreaData.length > 0 ? { silent: true, data: markAreaData } : undefined;

    const showPeak = peakSeriesIndexByAxis.get(vis.axis) === idx && vis.maxValue !== null && vis.maxAt !== null;
    const peakOverThreshold =
      showPeak && vis.axis === 0 && thresholdVal !== null && vis.maxValue !== null && vis.maxValue > thresholdVal;
    const peakColor = peakOverThreshold ? rt.colors.bad : vis.color;
    const peakRatio = showPeak && spanMs > 0 ? (vis.maxAt! - winStart) / spanMs : 0.5;
    const peakAlign: 'left' | 'center' | 'right' =
      peakRatio < 0.18 ? 'left' : peakRatio > 0.82 ? 'right' : 'center';
    // A peak at the top tick would otherwise paint directly over the incident caption.
    const axis = bounds.get(vis.axis)!;
    const peakBelow = hlStart !== null && hlEnd !== null && vis.maxValue !== null
      && vis.maxValue - (axis.min ?? 0) > axis.span * 0.5;
    const markPoint = showPeak
      ? {
          silent: true,
          symbol: 'circle',
          symbolSize: isStatic ? 6 : 7,
          itemStyle: isStatic
            ? { color: peakColor }
            : {
                color: peakColor,
                borderColor: rt.colors.background,
                borderWidth: 2,
                shadowBlur: 6,
                shadowColor: hexWithAlpha(peakColor, 0.35),
              },
          label: {
            show: true,
            position: peakBelow ? 'bottom' : 'top',
            align: peakAlign,
            distance: 5,
            formatter: () => safeRichText(formatScaledValue(vis.maxValue!, scale, true)),
            color: peakColor,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.annotation,
            fontWeight: 600,
          },
          data: [{ coord: [vis.maxAt!, vis.maxValue!] }],
        }
      : undefined;

    if (isSparse) {
      const validPts = s.points
        .filter((pt): pt is [number, number] => typeof pt[1] === 'number' && Number.isFinite(pt[1]))
        .map(([ts, v]) =>
          vis.axis === 0 && thresholdVal !== null && v > thresholdVal
            ? { value: [ts, v], itemStyle: { color: rt.colors.bad } }
            : [ts, v],
        );
      return {
        name: vis.name,
        type: 'scatter' as const,
        xAxisIndex: safePanelIdx,
        yAxisIndex: safePanelIdx,
        symbol: 'circle',
        symbolSize: isSlide ? 8 : 7,
        itemStyle: { color: vis.color },
        label: {
          show: true,
          position: 'top' as const,
          distance: 5,
          color: rt.colors.text,
          fontFamily: rt.fontFamily,
          fontSize: rt.fontSize.annotation,
          formatter: (raw: unknown) => {
            const entry = raw as { value?: [number, number] };
            const val = entry.value?.[1];
            return typeof val === 'number' ? safeRichText(formatScaledValue(val, scale, true)) : '';
          },
        },
        markLine,
        markArea,
        data: validPts,
      };
    }

    const gapBrokenPoints = sampling.series[idx].plot;
    const isContextSeries = vis.role === 'previous' || vis.role === 'baseline' || vis.role === 'forecast';
    const softInteractiveWash = !isStatic && !filled && !isContextSeries && series.length <= 2;
    const areaStyle = filled
      ? useThresholdVisualMap
        ? { opacity: rt.line.areaOpacity }
        : isStatic
          ? { color: vis.color, opacity: rt.line.areaOpacity }
          : { color: areaLinearGradient(vis.color, Math.max(rt.line.areaOpacity + 0.08, 0.22), 0.01) }
      : softInteractiveWash
        ? useThresholdVisualMap
          ? { opacity: 0.08 }
          : { color: areaLinearGradient(vis.color, series.length === 1 ? 0.18 : 0.12, 0) }
        : undefined;
    return {
      name: vis.name,
      type: 'line' as const,
      xAxisIndex: safePanelIdx,
      yAxisIndex: safePanelIdx,
      showSymbol: vis.validCount <= 12 || sampling.series[idx].notice === 'gaps',
      symbol: 'circle',
      symbolSize: isSlide ? 6 : 4,
      smooth: false,
      connectNulls: false,
      // Omit explicit lineStyle/itemStyle/areaStyle colors when visualMap is active so ECharts
      // applies the piecewise threshold gradient instead of overriding it with the series color.
      lineStyle: useThresholdVisualMap
        ? { width: rt.line.width, type: vis.dash }
        : {
            width: rt.line.width,
            color: vis.color,
            type: vis.dash,
          },
      itemStyle: useThresholdVisualMap ? undefined : { color: vis.color },
      areaStyle,
      endLabel: useEndLabel
        ? {
            show: true,
            distance: 6,
            color: vis.color,
            fontFamily: rt.fontFamily,
            fontSize: rt.fontSize.label,
            formatter: () => safeRichText(labelTexts[idx]),
          }
        : undefined,
      labelLayout: useEndLabel ? { moveOverlap: 'shiftY' as const } : undefined,
      emphasis: { focus: 'series' as const, ...(isStatic ? {} : { lineStyle: { width: rt.line.width + 0.75 } }) },
      markLine,
      markArea,
      markPoint,
      data: gapBrokenPoints,
    };
  });

  const sparseTotal = allSparseSingle ? visuals.reduce((acc, v) => acc + v.validCount, 0) : 0;
  const sparseHeadline = allSparseSingle
    ? (labels?.onlySamples ? labels.onlySamples(sparseTotal) : `Only ${sparseTotal} samples`)
    : '';

  return {
    height: totalHeight,
    samplingNotice: sampling.notice,
    usesEndLabel: useEndLabel,
    resolvedUnit: primaryScale.unit || formatUnitLabel(unit),
    summaryText: `${series.length} series, ${validValues.length} samples`,
    degraded: allSparseSingle
      ? {
          shape: 'sparse',
          headline: sparseHeadline,
          sampleCount: sparseTotal,
          seriesName: series.length === 1 ? visuals[0]?.name : undefined,
          unit: primaryScale.unit || unit,
          window: [winStart, winEnd],
          color: visuals[0]?.color,
        }
      : undefined,
    option: {
      // The animated clipping frame can interpolate a line's end label through a missing sample (NaN).
      // Keep the panel fade, and paint labelled series at their final coordinates.
      animation: isStatic || useEndLabel ? false : undefined,
      color: visuals.length > 0 ? visuals.map(v => v.color) : rt.colors.categorical,
      tooltip: isStatic
        ? { show: false }
        : {
            ...baseTooltip(rt),
            trigger: 'axis',
            axisPointer: {
              type: 'line',
              lineStyle: { color: rt.colors.axis, width: 1, type: 'solid' as const },
            },
            formatter: (raw: unknown) => {
              const items = (Array.isArray(raw) ? raw : [raw]) as {
                seriesName?: string;
                seriesIndex?: number;
                value?: [number, number | null];
              }[];
              const ts = items[0]?.value?.[0];
              const header =
                typeof ts === 'number'
                  ? indexed ? '#' + (ts + 1) : formatDateTime(ts, timezone, {
                      month: '2-digit',
                      day: '2-digit',
                      hour: '2-digit',
                      minute: '2-digit',
                      second: spanMs <= 5 * 60_000 ? '2-digit' : undefined,
                      hourCycle: 'h23',
                    })
                  : '';
              const sorted = [...items].sort((a, b) => {
                const av = a.value?.[1];
                const bv = b.value?.[1];
                const va = typeof av === 'number' ? av : -Infinity;
                const vb = typeof bv === 'number' ? bv : -Infinity;
                return vb - va;
              });
              const lines = sorted
                .map(item => {
                  const v = item.value?.[1];
                  const vis = visuals[item.seriesIndex ?? 0];
                  const itemScale = scaleByAxis.get(vis?.axis ?? 0) ?? primaryScale;
                  const formatted = v === null || v === undefined ? '—' : formatScaledValue(v, itemScale, true);
                  return `${safeRichText(item.seriesName || vis?.name || '')}: ${safeRichText(formatted)}`;
                })
                .filter(Boolean);
              return header ? `${safeRichText(header)}\n${lines.join('\n')}` : lines.join('\n');
            },
          },
      ...(showBottomLegend ? {
        legend: {
          bottom: 0,
          left: 0,
          type: 'scroll',
          itemWidth: 12,
          itemHeight: 2,
          selected,
          textStyle: { color: rt.colors.muted, fontFamily: rt.fontFamily, fontSize: rt.fontSize.label },
        },
      } : hiddenSeries?.size ? { legend: { show: false, selected } } : {}),
      ...(visualMaps.length ? { visualMap: visualMaps.length === 1 ? visualMaps[0] : visualMaps } : {}),
      grid: isSinglePanel ? grids[0] : grids,
      xAxis: isSinglePanel ? xAxes[0] : xAxes,
      yAxis: isSinglePanel ? yAxes[0] : yAxes,
      series: echartsSeries,
    },
  };
}
