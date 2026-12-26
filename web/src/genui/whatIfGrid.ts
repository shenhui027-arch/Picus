export interface WhatIfGrid {
  min: number;
  max: number;
  step: number;
  /** The final selectable tick. Only the declared max is a strict input bound. */
  last: number;
}

export function defaultControlStep(min: number, max: number, step?: number): number {
  if (step !== undefined) return step;
  const span = max - min;
  if (span >= 10 && Number.isInteger(min) && Number.isInteger(max)) return 1;
  const exponent = Number(span.toExponential().split('e')[1]);
  return Number(`1e${exponent - 2}`);
}

// Work in common decimal units, matching the Go contract and native range
// inputs, including exact half steps and bounds such as min=.1, max=.3.
function tick(min: number, step: number, value: number, nearest: boolean): number {
  const parts = [min, step, value].map(n => {
    const [digits, power] = n.toExponential().split('e');
    const integer = digits.replace('.', '');
    return { digits: BigInt(integer), power: Number(power) - (integer.replace('-', '').length - 1) };
  });
  const scale = Math.min(...parts.map(p => p.power));
  const [start, stride, end] = parts.map(p => p.digits * 10n ** BigInt(p.power - scale));
  const ticks = (end - start + (nearest ? stride / 2n : 0n)) / stride;
  return Number(`${start + ticks * stride}e${scale}`);
}

export function whatIfGrid(control: { min: number; max: number; step?: number }): WhatIfGrid | null {
  const { min, max } = control;
  const step = defaultControlStep(min, max, control.step);
  if (!Number.isFinite(max - min) || max <= min || !Number.isFinite(step) || step <= 0
    || min + step === min || max - step === max) return null;
  return { min, max, step, last: tick(min, step, max, false) };
}

export function snapWhatIfValue(grid: WhatIfGrid, value: number): number {
  return tick(grid.min, grid.step, Math.min(grid.last, Math.max(grid.min, value)), true);
}

export function alignedWhatIfValue(grid: WhatIfGrid, value: number): boolean {
  if (!Number.isFinite(value) || value < grid.min || value > grid.max) return false;
  const snapped = snapWhatIfValue(grid, value);
  return Math.abs(value - snapped) <= Math.min(grid.step / 8, 4 * Number.EPSILON * Math.max(Math.abs(value), Math.abs(snapped)));
}
