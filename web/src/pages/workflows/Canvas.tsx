import {
  Background, BackgroundVariant, BaseEdge, EdgeLabelRenderer, getBezierPath, Handle, MiniMap, Position, ReactFlow, SelectionMode, useNodesInitialized, useReactFlow,
  type Connection, type EdgeChange, type EdgeProps, type IsValidConnection, type NodeChange, type NodeProps, type OnConnect,
} from '@xyflow/react';
import '@xyflow/react/dist/base.css';
import { Maximize, Minus, Plus, X } from 'lucide-react';
import { createContext, memo, useContext, useEffect, useMemo, useRef, type DragEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Tooltip } from '../../ui';
import { motionMs, viewMotion } from '../topology/motion';
import type { Catalog, RunStep, StepStatus } from './api';
import { NODE_W, type StepNode, type TriggerNode, type WfEdge, type WfNode } from './model';
import { stepStatusIcons, TypeMark, useStepSummary, useTriggerSummary } from './parts';
import { fitGraph, PANEL_COVER, revealNode } from './viewport';
import './workflows.css';

type CanvasMode = 'edit' | 'view' | 'run';

/** What every node and edge reads; nodes re-render when it changes, which is rare. */
interface CanvasState {
  mode: CanvasMode;
  catalog: Catalog | undefined;
  /** Problems per node id ('trigger' for the trigger). */
  issues: Map<string, number>;
  /** In a run: each step's state; an absent step has not started. */
  runSteps?: Map<string, RunStep>;
  /** In a run: it never started (skipped at the concurrency limit), so nothing in it ran. */
  runSkipped?: boolean;
  /** In a run: the edges the run went along. */
  walked?: Set<string>;
  onDeleteEdge?: (id: string) => void;
}

const noIssues = new Map<string, number>();
const CanvasContext = createContext<CanvasState>({ mode: 'view', catalog: undefined, issues: noIssues });

function IssueMark({ count }: { count: number }) {
  const { t } = useTranslation('workflows');
  if (!count) return null;
  return (
    <span role="img" aria-label={t('editor.issueCount', { count })} className="wf-issue absolute -right-2 -top-2 grid h-[18px] min-w-[18px] place-items-center rounded-full bg-bad px-1 text-[11px] font-semibold leading-none text-bg">
      {count}
    </span>
  );
}

function StatusMark({ status }: { status: StepStatus }) {
  const { t } = useTranslation('workflows');
  const Icon = stepStatusIcons[status];
  return (
    <Tooltip content={t(`stepStatus.${status}`)}>
      <span key={status} tabIndex={-1} className={`chat-pop grid size-5 shrink-0 place-items-center rounded-full wf-tone-${status}`}>
        <Icon size={12} strokeWidth={2.5} aria-label={t(`stepStatus.${status}`)} className={status === 'running' ? 'animate-spin' : ''} />
      </span>
    </Tooltip>
  );
}

function Card({ selected, status, invalid, children }: { selected: boolean; status?: StepStatus; invalid: boolean; children: ReactNode }) {
  return (
    <div
      data-selected={selected || undefined} data-status={status} data-invalid={invalid || undefined}
      style={{ width: NODE_W }}
      className="wf-node relative rounded-[10px] border border-line-strong bg-panel px-3 py-2.5 text-fg"
    >
      {children}
    </div>
  );
}

const TriggerView = memo(function TriggerView({ data, selected }: NodeProps<TriggerNode>) {
  const { t } = useTranslation('workflows');
  const { mode, issues, runSkipped } = useContext(CanvasContext);
  const summary = useTriggerSummary()(data.trigger);
  return (
    <Card selected={selected} invalid={!!issues.get('trigger')} status={mode === 'run' ? (runSkipped ? 'skipped' : 'succeeded') : undefined}>
      <div className="flex items-center gap-2.5">
        <TypeMark type="trigger" trigger={data.trigger.type} />
        <div className="min-w-0 flex-1">
          <p className="m-0 truncate text-[13px] font-semibold leading-5">{t(`trigger.type.${data.trigger.type}`)}</p>
          <p className="m-0 truncate text-[11px] leading-4 text-muted">{summary}</p>
        </div>
      </div>
      <IssueMark count={issues.get('trigger') ?? 0} />
      <Handle type="source" id="out" position={Position.Right} isConnectable={mode === 'edit'} className="wf-handle" />
    </Card>
  );
});

const StepView = memo(function StepView({ id, data, selected }: NodeProps<StepNode>) {
  const { t } = useTranslation('workflows');
  const { mode, issues, catalog, runSteps, runSkipped } = useContext(CanvasContext);
  const { step } = data;
  const summary = useStepSummary(catalog)(step);
  const runStep = mode === 'run' ? runSteps?.get(id) : undefined;
  const status = mode === 'run' ? runStep?.status ?? (runSkipped ? 'skipped' : 'pending') : undefined;
  const outputObj = runStep?.output as Record<string, unknown> | null | undefined;
  const pageVersion =
    step.type === 'page' && outputObj && typeof outputObj.version === 'number'
      ? outputObj.version
      : step.type === 'ai' && outputObj?.page && typeof (outputObj.page as { version?: unknown }).version === 'number'
        ? (outputObj.page as { version: number }).version
        : null;
  const count = issues.get(id) ?? 0;
  const edit = mode === 'edit';
  return (
    <Card selected={selected} invalid={count > 0} status={status}>
      <Handle type="target" id="in" position={Position.Left} isConnectable={edit} className="wf-handle" />
      <div className="flex items-center gap-2.5">
        <TypeMark type={step.type} />
        <div className={`min-w-0 flex-1 ${step.type === 'condition' ? 'pr-6' : ''}`}>
          <p className="m-0 truncate text-[13px] font-semibold leading-5">{step.name || t(`type.${step.type}`)}</p>
          <p className="m-0 truncate text-[11px] leading-4 text-muted">{summary}</p>
        </div>
        {pageVersion !== null && (
          <span className="shrink-0 rounded bg-accent-soft px-1.5 py-px font-mono text-[10px] font-semibold text-accent-text">
            v{pageVersion}
          </span>
        )}
        {status && <StatusMark status={status} />}
      </div>
      <IssueMark count={count} />
      {step.type === 'condition' ? (
        <>
          <Handle type="source" id="true" position={Position.Right} isConnectable={edit} className="wf-handle wf-handle-true" style={{ top: '30%' }} />
          <Handle type="source" id="false" position={Position.Right} isConnectable={edit} className="wf-handle" style={{ top: '70%' }} />
          <span aria-hidden className="pointer-events-none absolute right-3.5 top-[30%] -translate-y-1/2 text-[10px] font-semibold leading-none text-ok">{t('branch.true')}</span>
          <span aria-hidden className="pointer-events-none absolute right-3.5 top-[70%] -translate-y-1/2 text-[10px] font-semibold leading-none text-dim">{t('branch.false')}</span>
        </>
      ) : (
        <Handle type="source" id="out" position={Position.Right} isConnectable={edit} className="wf-handle" />
      )}
    </Card>
  );
});

function EdgeView({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data, selected }: EdgeProps<WfEdge>) {
  const { t } = useTranslation('workflows');
  const { mode, walked, onDeleteEdge } = useContext(CanvasContext);
  const [path, labelX, labelY] = getBezierPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, curvature: 0.35 });
  // Between cards set close together the label would sit on a card; the card's own yes / no marks say it there.
  const branch = targetX - sourceX >= 84 ? data?.branch : undefined;
  const dashed = data?.branch === 'false';
  const lit = walked?.has(id);
  const deletable = mode === 'edit' && selected;
  return (
    <>
      <BaseEdge id={id} path={path} interactionWidth={18} className={`wf-edge-path ${lit ? 'wf-walked' : ''} ${dashed ? 'wf-branch-false' : ''}`} />
      {(branch || deletable) && (
        <EdgeLabelRenderer>
          <div
            style={{ transform: `translate(-50%, -50%) translate(${labelX}px, ${labelY}px)` }}
            className="nodrag nopan pointer-events-auto absolute flex items-center gap-1"
          >
            {branch && (
              <span className={`wf-edge-label rounded border border-line bg-panel px-1.5 text-[11px] font-semibold leading-[18px] ${branch === 'true' ? 'text-ok' : 'text-muted'} ${lit ? 'border-line-strong' : ''}`}>
                {t(`branch.${branch}`)}
              </span>
            )}
            {deletable && (
              <button
                type="button" aria-label={t('editor.deleteEdge')} onClick={() => onDeleteEdge?.(id)}
                className="wf-edge-delete grid size-5 place-items-center rounded-full border border-line-strong bg-panel text-muted hover:border-bad-line hover:bg-bad-soft hover:text-bad-text"
              >
                <X size={11} strokeWidth={2.5} aria-hidden />
              </button>
            )}
          </div>
        </EdgeLabelRenderer>
      )}
    </>
  );
}

const nodeTypes = { trigger: TriggerView, step: StepView };
const edgeTypes = { wf: EdgeView };

function ZoomButtons({ onFit }: { onFit: () => void }) {
  const { t } = useTranslation('workflows');
  const flow = useReactFlow();
  const button = 'motion-fast grid size-8 place-items-center text-muted transition-colors hover:bg-panel-2 hover:text-fg';
  return (
    <div className="absolute bottom-4 left-4 z-10 flex flex-col overflow-hidden rounded-lg border border-line-strong bg-panel shadow-lg shadow-black/30">
      <Tooltip content={t('canvas.zoomIn')} side="right">
        <button type="button" aria-label={t('canvas.zoomIn')} className={`${button} border-b border-line`} onClick={() => void flow.zoomIn(viewMotion())}><Plus size={15} aria-hidden /></button>
      </Tooltip>
      <Tooltip content={t('canvas.zoomOut')} side="right">
        <button type="button" aria-label={t('canvas.zoomOut')} className={`${button} border-b border-line`} onClick={() => void flow.zoomOut(viewMotion())}><Minus size={15} aria-hidden /></button>
      </Tooltip>
      <Tooltip content={t('canvas.fit')} side="right">
        <button type="button" aria-label={t('canvas.fit')} className={button} onClick={onFit}><Maximize size={14} aria-hidden /></button>
      </Tooltip>
    </div>
  );
}

interface CanvasProps {
  mode: CanvasMode;
  nodes: WfNode[];
  edges: WfEdge[];
  catalog: Catalog | undefined;
  issues?: Map<string, number>;
  runSteps?: Map<string, RunStep>;
  runSkipped?: boolean;
  walked?: Set<string>;
  /** The card to keep in sight of the side panel; a new `focusKey` brings it back again. */
  focusId?: string | null;
  focusKey?: number;
  /** Whether the side panel is open over the right of the canvas. */
  panelOpen?: boolean;
  onNodesChange?: (changes: NodeChange<WfNode>[]) => void;
  onEdgesChange?: (changes: EdgeChange<WfEdge>[]) => void;
  onConnect?: OnConnect;
  isValidConnection?: (connection: Connection) => boolean;
  onDeleteEdge?: (id: string) => void;
  /** Asked before the keyboard (or deleteElements) removes cards or connections. */
  onBeforeDelete?: () => Promise<boolean>;
  onDrop?: (event: DragEvent<HTMLDivElement>) => void;
  children?: ReactNode;
}

/**
 * The workflow graph, left to right: the trigger first, steps as cards, connections as curves.
 * In `edit` mode cards move, connect and delete; `view` and `run` only look (a run overlays each
 * step's state and lights up the path it took). Fitting and following the selection leave out the
 * part of the canvas the side panel covers.
 */
export function Canvas({ mode, nodes, edges, catalog, issues, runSteps, runSkipped, walked, focusId, focusKey, panelOpen = false, onNodesChange, onEdgesChange, onConnect, isValidConnection, onDeleteEdge, onBeforeDelete, onDrop, children }: CanvasProps) {
  const { t } = useTranslation('workflows');
  const flow = useReactFlow<WfNode, WfEdge>();
  const box = useRef<HTMLDivElement>(null);
  const edit = mode === 'edit';
  // One value for as long as its parts hold still, so dragging a card re-renders that card and not every other one.
  const state = useMemo<CanvasState>(() => ({ mode, catalog, issues: issues ?? noIssues, runSteps, runSkipped, walked, onDeleteEdge }), [mode, catalog, issues, runSteps, runSkipped, walked, onDeleteEdge]);
  const fit = (duration: number) => fitGraph(flow, box.current, panelOpen ? PANEL_COVER : 0, duration);

  // The first fit waits until every card has been measured and the canvas has its size.
  const measured = useNodesInitialized();
  const fitted = useRef(false);
  useEffect(() => {
    if (!measured || fitted.current) return;
    const frame = requestAnimationFrame(() => {
      fitted.current = true;
      fit(0);
      if (focusId && panelOpen) revealNode(flow, box.current, PANEL_COVER, focusId, 0);
    });
    return () => cancelAnimationFrame(frame);
  });

  // The selected card slides out from under the panel when the panel opens or the selection moves.
  useEffect(() => {
    if (!focusId || !panelOpen) return;
    const frame = requestAnimationFrame(() => revealNode(flow, box.current, PANEL_COVER, focusId, motionMs('slow')));
    return () => cancelAnimationFrame(frame);
  }, [flow, focusId, focusKey, panelOpen]);

  return (
    <CanvasContext.Provider value={state}>
      <div
        ref={box}
        className={`picus-wf relative h-full w-full ${mode === 'run' ? 'wf-run' : ''} ${edit ? '' : 'wf-readonly'}`}
        onDragOver={edit ? event => { if (event.dataTransfer.types.includes(dragType)) { event.preventDefault(); event.dataTransfer.dropEffect = 'move'; } } : undefined}
        onDrop={edit ? onDrop : undefined}
      >
        <ReactFlow<WfNode, WfEdge>
          nodes={nodes}
          edges={edges}
          nodeTypes={nodeTypes}
          edgeTypes={edgeTypes}
          colorMode="dark"
          onNodesChange={onNodesChange}
          onEdgesChange={onEdgesChange}
          onConnect={onConnect}
          isValidConnection={isValidConnection as IsValidConnection<WfEdge> | undefined}
          onBeforeDelete={onBeforeDelete}
          nodesDraggable={edit}
          nodesConnectable={edit}
          elementsSelectable
          edgesFocusable={edit}
          deleteKeyCode={edit ? ['Backspace', 'Delete'] : null}
          selectionKeyCode="Shift"
          selectionMode={SelectionMode.Partial}
          multiSelectionKeyCode={['Meta', 'Control']}
          connectionRadius={28}
          snapToGrid
          snapGrid={[10, 10]}
          minZoom={0.2}
          maxZoom={1.75}
          proOptions={{ hideAttribution: true }}
          aria-label={t('canvas.label')}
        >
          <Background variant={BackgroundVariant.Dots} gap={20} size={1} />
          <MiniMap
            pannable zoomable ariaLabel={t('canvas.minimap')} position="bottom-left"
            nodeClassName={node => (node.type === 'trigger' ? 'wf-mm-trigger' : `wf-mm-${(node as StepNode).data.step.type}`)}
            style={{ width: 168, height: 112 }}
          />
        </ReactFlow>
        <ZoomButtons onFit={() => fit(motionMs('slow'))} />
        {children}
      </div>
    </CanvasContext.Provider>
  );
}

/** The drag payload of a palette entry: the step type. */
export const dragType = 'application/x-picus-step';
