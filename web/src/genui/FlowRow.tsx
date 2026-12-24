import { Children, Component, createRef, type HTMLAttributes, type ReactNode } from 'react';
import { readMotionDurations } from '../ui/chart/theme';
import { SequenceContext, type EntranceQueue } from './flowSequence';
import { settleDrawing } from './drawing';

type Props = HTMLAttributes<HTMLDivElement> & { kids: ReactNode[]; inline?: boolean; weights?: (number | undefined)[] };
type State = { shown: number };
type Box = { x: number; y: number; width: number; height: number };
type Cell = { box: Box; parts: Map<HTMLElement, Box> };
type Positions = Map<HTMLElement, Cell>;

// Coordinates are relative to the row, so automatic scrolling of a long
// answer isn't mistaken for a change to the card layout.
function measure(row: HTMLElement) {
  const origin = row.getBoundingClientRect();
  const bounds = (el: HTMLElement) => {
    const { x, y, width, height } = el.getBoundingClientRect();
    return { x: x - origin.x, y: y - origin.y, width, height };
  };
  const cells: Positions = new Map();
  for (const cell of row.children) {
    if (!(cell instanceof HTMLElement)) continue;
    const box = bounds(cell);
    if (!box.width || !box.height) continue;
    const parts = new Map<HTMLElement, Box>();
    // Position the leaf labels, not their flex/grid containers. A nested
    // row owns its own projection.
    const targets = '[data-tile] > :not([data-flow-parts]), [data-flow-parts] > *, figcaption > *, .picus-a2ui-card > span';
    for (const el of cell.querySelectorAll<HTMLElement>(targets)) {
      if (el.closest('.picus-a2ui-grid, .picus-a2ui-strip, .picus-a2ui-lane') !== row) continue;
      const part = bounds(el);
      if (part.width && part.height) parts.set(el, part);
    }
    cells.set(cell, { box, parts });
  }
  return cells;
}

// Invert the parent's scale at the same point on its easing curve. Text
// keeps its type size, while an actual plot follows its available width.
export function partProjection(from: Box, to: Box, start: Box, end: Box, plot: boolean, progress: number) {
  const mix = (a: number, b: number) => a + (b - a) * progress;
  const x = mix(from.width / to.width, 1), y = mix(from.height / to.height, 1);
  return {
    left: mix(start.x - from.x, end.x - to.x) / x - (end.x - to.x),
    top: mix(start.y - from.y, end.y - to.y) / y - (end.y - to.y),
    scaleX: (plot ? mix(start.width / end.width, 1) : 1) / x,
    scaleY: (plot ? mix(start.height / end.height, 1) : 1) / y,
  };
}

function clamp(value: number, min: number, max: number) {
  return Math.min(max, Math.max(min, value));
}

function readLayoutDuration(row: HTMLElement): number {
  if (typeof getComputedStyle === 'function') {
    const raw = getComputedStyle(row).getPropertyValue('--motion-layout').trim();
    if (raw) return parseFloat(raw) || 0;
  }
  return readMotionDurations(row).slow;
}

function project(before: Positions, after: Positions, play: (el: HTMLElement, frames: Keyframe[]) => void) {
  let edge = 0;
  for (const [cell, { box: to, parts }] of after) {
    const previous = before.get(cell);
    // Let newly arrived siblings enter calmly in place (or with a gentle
    // nudge) instead of flying across the row during rapid micro-waves.
    if (!previous) {
      const nudge = to.x ? Math.min(Math.max(0, edge), 20) : 0;
      edge = 0;
      if (nudge >= 1) {
        play(cell, [
          { transformOrigin: '0 0', transform: `translate(${nudge}px,0)` },
          { transformOrigin: '0 0', transform: 'translate(0,0)' },
        ]);
      }
      continue;
    }
    const rawFrom = previous.box;
    const dx = rawFrom.x - to.x, dy = rawFrom.y - to.y;
    edge = dx + rawFrom.width - to.width;
    // Bound scale ratios so rapid mid-flight arrivals never squash cards.
    const sx = clamp(rawFrom.width / to.width, 0.72, 1.35);
    const sy = clamp(rawFrom.height / to.height, 0.75, 1.35);
    if (Math.abs(dx) < 1 && Math.abs(dy) < 1 && Math.abs(sx - 1) < 0.01 && Math.abs(sy - 1) < 0.01) continue;
    const from = { x: rawFrom.x, y: rawFrom.y, width: to.width * sx, height: to.height * sy };
    play(cell, [
      { transformOrigin: '0 0', transform: `translate(${dx}px,${dy}px) scale(${sx},${sy})` },
      { transformOrigin: '0 0', transform: 'translate(0,0) scale(1,1)' },
    ]);
    for (const [part, end] of parts) {
      const start = previous.parts.get(part);
      if (!start) continue;
      // The inverse of a linear scale isn't linear. Sample it once per
      // transition so the compositor can move the whole row without layout
      // reads or React renders on each animation frame.
      const plot = part.hasAttribute('data-flow-plot');
      play(part, Array.from({ length: 17 }, (_, i) => {
        const { left, top, scaleX, scaleY } = partProjection(from, to, start, end, plot, i / 16);
        return { transformOrigin: '0 0', transform: `translate(${left}px,${top}px) scale(${scaleX},${scaleY})` };
      }));
    }
  }
}

/** Shared streaming layout for summary strips and grids. Capture before
 * React mutates the DOM, including any unfinished transition on screen. */
export class FlowRow extends Component<Props, State> {
  static contextType = SequenceContext;
  declare context: EntranceQueue | null;
  state = { shown: 0 };
  private queue: EntranceQueue | null = null;
  private row = createRef<HTMLDivElement>();
  private motion = new Set<Animation>();
  private cancelWait?: () => void;

  static getDerivedStateFromProps({ kids }: Props, { shown }: State) {
    return shown > kids.length ? { shown: kids.length } : null;
  }

  private reveal = (finished: () => void) => {
    this.setState(({ shown }) => ({ shown: shown + 1 }), () => {
      // The SDK can commit the root of a new surface separately from this
      // slot. Sample at paint, when its children and their effects exist.
      const cell = this.row.current?.lastElementChild;
      if (!cell || !this.queue) return finished();
      this.cancelWait = settleDrawing(cell, this.motion, finished);
    });
  };

  private syncQueue() {
    const queue = this.context;
    if (this.queue !== queue) {
      if (this.queue) this.cancelWait?.();
      this.queue?.remove(this.reveal);
      this.queue = queue;
    }
    queue?.request(this.reveal, this.state.shown < this.props.kids.length ? this.row.current : null);
  }

  componentDidMount() {
    this.syncQueue();
  }

  getSnapshotBeforeUpdate(previous: Props, state: State) {
    const row = this.row.current;
    if (!row || !this.context || this.props.inline || previous.inline || !state.shown ||
        state.shown === this.state.shown || !row.animate) return null;
    return measure(row);
  }

  componentDidUpdate(_: Props, __: State, before: Positions | null) {
    this.syncQueue();
    const row = this.row.current;
    if (!this.queue) this.stopMotion();
    if (!row || !before) return;
    this.stopMotion();
    const duration = readLayoutDuration(row);
    if (!duration) return;
    const play = (el: HTMLElement, frames: Keyframe[]) => {
      const motion = el.animate(frames, { duration, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' });
      this.motion.add(motion);
      motion.onfinish = motion.oncancel = () => this.motion.delete(motion);
    };
    project(before, measure(row), play);
    if (this.motion.size) play(row, [{ overflow: 'clip' }, { overflow: 'clip' }]);
  }

  private stopMotion() {
    for (const animation of this.motion) animation.cancel();
    this.motion.clear();
  }

  componentWillUnmount() {
    const queue = this.queue;
    this.queue = null;
    // React may reconnect this exact row during the same commit. Its
    // in-flight drawing turn still belongs to it in that case.
    if (queue) queueMicrotask(() => {
      if (this.queue !== queue) {
        this.cancelWait?.();
        queue.remove(this.reveal);
      }
    });
    this.stopMotion();
  }

  render() {
    const { kids, inline, className, weights, ...props } = this.props;
    const visible = this.context ? kids.slice(0, this.state.shown) : kids;
    return <div ref={this.row} className={inline ? 'contents' : visible.length ? className : 'hidden'} {...props}>
      {Children.map(visible, (child, index) => (
        <div className={inline ? 'contents' : 'flex flex-col'} role={props.role === 'list' ? 'listitem' : undefined}
          style={weights?.[index] != null ? { flex: weights[index] } : undefined}>{child}</div>
      ))}
    </div>;
  }
}
