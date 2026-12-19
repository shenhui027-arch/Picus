import { connect, disConnect, type EChartsType } from 'echarts/core';

const groups = new Map<string, Set<EChartsType>>();

/** Connects an ECharts instance into a named synchronized crosshair/tooltip group. */
export function connectChartGroup(group: string, chart: EChartsType): void {
  if (!group || chart.isDisposed()) return;
  let members = groups.get(group);
  if (!members) {
    members = new Set();
    groups.set(group, members);
  }
  chart.group = group;
  members.add(chart);
  for (const member of members) {
    if (member.isDisposed()) members.delete(member);
  }
  if (members.size > 0) connect(group);
}

/** Detaches an ECharts instance from a synchronized group and cleans up empty groups. */
export function disconnectChartGroup(group: string, chart: EChartsType): void {
  if (!group) return;
  const members = groups.get(group);
  if (!chart.isDisposed() && chart.group === group) {
    chart.group = '';
  }
  if (!members) return;
  members.delete(chart);
  for (const member of members) {
    if (member.isDisposed()) members.delete(member);
  }
  if (members.size === 0) {
    groups.delete(group);
    disConnect(group);
  }
}
