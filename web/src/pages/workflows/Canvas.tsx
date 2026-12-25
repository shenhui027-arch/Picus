import * as PopoverPrimitive from '@radix-ui/react-popover';
import {
  Background, BackgroundVariant, BaseEdge, EdgeLabelRenderer, getBezierPath, Handle, MiniMap, Position, ReactFlow, SelectionMode, useNodesInitialized, useReactFlow,
  type Connection, type EdgeChange, type EdgeProps, type IsValidConnection, type NodeChange, type NodeProps, type OnConnect, type OnConnectEnd, type OnConnectStart,
} from '@xyflow/react';
import '@xyflow/react/dist/base.css';
import { Maximize, Minus, Plus, RotateCw, ShieldAlert, Split, X } from 'lucide-react';
import { createContext, memo, useCallback, useContext, useEffect, useMemo, useRef, useState, type DragEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { IconButton, Popover, PopoverContent, Tooltip } from '../../ui';
import { useColorMode } from '../../ui/useColorMode';
import { motionMs, viewMotion } from '../topology/motion';
import type { CanvasNote, Catalog, RunStep, StepStatus, StepType } from './api';
import { NODE_W, stepTypes, type StepNode, type TriggerNode, type WfEdge, type WfNode } from './model';
import { NotesLayer } from './NotesLayer';
import { stepStatusIcons, TypeMark, useFormatDurationMs, useStepSummary, useTriggerSummary } from './parts';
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
  /** In a run: edges leading into a currently active/running step. */
  runningEdges?: Set<string>;
  onDeleteEdge?: (id: string) => void;
  onInsertOnEdge?: (id: string, type: StepType) => void;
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
  const cron = data.trigger.type === 'schedule' ? data.trigger.cron?.trim() : '';
  return (
    <Card selected={selected} invalid={!!issues.get('trigger')} status={mode === 'run' ? (runSkipped ? 'skipped' : 'succeeded') : undefined}>
      <div className="flex items-center gap-2.5">
        <TypeMark type="trigger" trigger={data.trigger.type} />
        <div className="min-w-0 flex-1">
          <p className="m-0 truncate text-[13px] font-semibold leading-5">{t(`trigger.type.${data.trigger.type}`)}</p>
          <p className="m-0 truncate text-[11px] leading-4 text-muted">{summary}</p>
        </div>
      </div>
      {cron && (
        <div className="mt-1.5 flex flex-wrap items-center gap-1">
          <span className="max-w-full truncate rounded bg-panel-2 px-1.5 py-px font-mono text-[10px] text-code-fg">
            {cron}
          </span>
          {data.trigger.timezone && (
            <span className="truncate rounded bg-panel-2/70 px-1.5 py-px font-mono text-[10px] text-dim">
              {data.trigger.timezone}
            </span>
          )}
        </div>
      )}
      <IssueMark count={issues.get('trigger') ?? 0} />
      <Handle type="source" id="out" position={Position.Right} isConnectable={mode === 'edit'} className="wf-handle" />
    </Card>
  );
});

const StepView = memo(function StepView({ id, data, selected }: NodeProps<StepNode>) {
  const { t } = useTranslation('workflows');
  const { mode, issues, catalog, runSteps, runSkipped } = useContext(CanvasContext);
  const formatMs = useFormatDurationMs();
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

  const hasRetry = Boolean(step.retry && step.retry.max_attempts > 1);
  const hasContinue = step.on_error === 'continue';
  const hasJoinAny = step.join_mode === 'any';
  const hasAttempt = mode === 'run' && typeof runStep?.attempt === 'number' && runStep.attempt > 1;
  const hasDuration = mode === 'run' && typeof runStep?.duration_ms === 'number';
  const queryToolBadge = step.type === 'query' && step.config.tool ? step.config.tool : null;
  const pageTemplateBadge = step.type === 'page' && step.config.template_key ? step.config.template_key : null;
  const showMetaRow = Boolean(hasRetry || hasContinue || hasJoinAny || hasAttempt || hasDuration || queryToolBadge || pageTemplateBadge);

  return (
    <Card selected={selected} invalid={count > 0} status={status}>
      <Handle type="target" id="in" position={Position.Left} isConnectable={edit} className="wf-handle" />
      <div className={`flex items-center gap-2.5 ${step.type === 'condition' ? 'pr-6' : ''}`}>
        <TypeMark type={step.type} />
        <div className="min-w-0 flex-1">
          <p className="m-0 truncate text-[13px] font-semibold leading-5">{step.name || t(`type.${step.type}`)}</p>
          <p className="m-0 truncate text-[11px] leading-4 text-muted">{summary}</p>
        </div>
        {pageVersion !== null && (
          <span className="shrink-0 rounded bg-accent-soft px-1.5 py-px font-mono text-[11px] font-semibold text-accent-text">
            v{pageVersion}
          </span>
        )}
        {status && <StatusMark status={status} />}
      </div>

      {showMetaRow && (
        <div className={`mt-1.5 flex flex-wrap items-center gap-1 ${step.type === 'condition' ? 'pr-6' : ''}`}>
          {queryToolBadge && (
            <span className="max-w-[130px] truncate rounded bg-panel-2 px-1.5 py-px font-mono text-[10px] text-code-fg">
              {queryToolBadge}
            </span>
          )}
          {pageTemplateBadge && (
            <span className="max-w-[120px] truncate rounded bg-panel-2 px-1.5 py-px font-mono text-[10px] text-muted">
              {pageTemplateBadge}
            </span>
          )}
          {hasRetry && (
            <Tooltip content={t('reliability.retryTooltip', { attempts: step.retry!.max_attempts, backoff: step.retry!.backoff_seconds })}>
              <span className="inline-flex items-center gap-0.5 rounded bg-panel-2 px-1 py-px font-mono text-[10px] tabular-nums text-muted">
                <RotateCw size={9} aria-hidden />
                {step.retry!.max_attempts}
              </span>
            </Tooltip>
          )}
          {hasContinue && (
            <Tooltip content={t('reliability.onErrorContinue')}>
              <span className="inline-flex items-center gap-0.5 rounded bg-warn-soft px-1.5 py-px text-[10px] font-medium text-warn">
                <ShieldAlert size={9} aria-hidden />
                {t('reliability.continueBadge')}
              </span>
            </Tooltip>
          )}
          {hasJoinAny && (
            <Tooltip content={t('reliability.joinAny')}>
              <span className="inline-flex items-center gap-0.5 rounded bg-info-soft px-1.5 py-px text-[10px] font-medium text-info">
                <Split size={9} aria-hidden />
                {t('reliability.joinAnyBadge')}
              </span>
            </Tooltip>
          )}
          {hasAttempt && (
            <span className="rounded bg-warn-soft px-1.5 py-px font-mono text-[10px] font-semibold tabular-nums text-warn">
              {t('detail.attemptShort', { count: runStep!.attempt })}
            </span>
          )}
          {hasDuration && (
            <span className="ml-auto rounded bg-panel-2/80 px-1.5 py-px font-mono text-[10px] tabular-nums text-dim">
              {formatMs(runStep!.duration_ms)}
            </span>
          )}
        </div>
      )}

      <IssueMark count={count} />
      {step.type === 'condition' ? (
        <>
          <Handle type="source" id="true" position={Position.Right} isConnectable={edit} className="wf-handle wf-handle-true" style={{ top: '30%' }} />
          <Handle type="source" id="false" position={Position.Right} isConnectable={edit} className="wf-handle" style={{ top: '70%' }} />
          <span aria-hidden className="pointer-events-none absolute right-3.5 top-[30%] -translate-y-1/2 text-[11px] font-semibold leading-none text-ok">{t('branch.true')}</span>
          <span aria-hidden className="pointer-events-none absolute right-3.5 top-[70%] -translate-y-1/2 text-[11px] font-semibold leading-none text-muted">{t('branch.false')}</span>
        </>
      ) : (
        <Handle type="source" id="out" position={Position.Right} isConnectable={edit} className="wf-handle" />
      )}
    </Card>
  );
});

function EdgeView({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data, selected }: EdgeProps<WfEdge>) {
  const { t } = useTranslation('workflows');
  const { mode, walked, runningEdges, onDeleteEdge, onInsertOnEdge } = useContext(CanvasContext);
  const [insertOpen, setInsertOpen] = useState(false);
  const [path, labelX, labelY] = getBezierPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, curvature: 0.35 });
  // Between cards set close together the label would sit on a card; the card's own yes / no marks say it there.
  const branch = targetX - sourceX >= 84 ? data?.branch : undefined;
  const dashed = data?.branch === 'false';
  const lit = walked?.has(id);
  const running = runningEdges?.has(id);
  const editable = mode === 'edit';
  const deletable = editable && selected;
  const canInsert = editable && Boolean(onInsertOnEdge);
  return (
    <>
      <BaseEdge
        id={id}
        path={path}
        interactionWidth={22}
        className={`wf-edge-path ${lit ? 'wf-walked' : ''} ${running ? 'wf-edge-running' : ''} ${dashed ? 'wf-branch-false' : ''}`}
      />
      {(branch || deletable || canInsert) && (
        <EdgeLabelRenderer>
          <div
            data-selected={selected || undefined}
            data-open={insertOpen || undefined}
            style={{ transform: `translate(-50%, -50%) translate(${labelX}px, ${labelY}px)` }}
            className="wf-edge-actions nodrag nopan pointer-events-auto absolute flex items-center gap-1"
          >
            {branch && (
              <span className={`wf-edge-label rounded border border-line bg-panel px-1.5 text-[11px] font-semibold leading-[18px] ${branch === 'true' ? 'text-ok' : 'text-muted'} ${lit ? 'border-line-strong' : ''}`}>
                {t(`branch.${branch}`)}
              </span>
            )}
            {canInsert && (
              <Popover open={insertOpen} onOpenChange={setInsertOpen}>
                <Tooltip content={t('canvas.insertStep')}>
                  <PopoverPrimitive.Trigger asChild>
                    <button
                      type="button"
                      aria-label={t('canvas.insertStep')}
                      className="wf-edge-insert motion-fast grid size-5 place-items-center rounded-full border border-line-strong bg-panel text-muted shadow-float transition-[opacity,transform,colors] hover:scale-110 hover:border-accent-fg hover:bg-accent-soft hover:text-accent-text"
                    >
                      <Plus size={11} strokeWidth={2.5} aria-hidden />
                    </button>
                  </PopoverPrimitive.Trigger>
                </Tooltip>
                <PopoverContent align="center" className="w-48 p-1">
                  <p className="m-0 px-2 py-1 text-[11px] font-semibold text-dim">{t('canvas.insertHere')}</p>
                  <div className="flex flex-col gap-0.5">
                    {stepTypes.map(type => (
                      <button
                        key={type}
                        type="button"
                        onClick={() => {
                          setInsertOpen(false);
                          onInsertOnEdge?.(id, type);
                        }}
                        className="motion-fast flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs font-medium text-fg transition-colors hover:bg-panel-2"
                      >
                        <TypeMark type={type} size="sm" />
                        <span>{t(`type.${type}`)}</span>
                      </button>
                    ))}
                  </div>
                </PopoverContent>
              </Popover>
            )}
            {deletable && (
              <IconButton
                tone="danger" label={t('editor.deleteEdge')} onClick={() => onDeleteEdge?.(id)}
                className="wf-edge-delete !size-5 rounded-full border border-line-strong bg-panel"
              >
                <X size={11} strokeWidth={2.5} aria-hidden />
              </IconButton>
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
  return (
    <div className="absolute bottom-4 left-4 z-10 flex flex-col overflow-hidden rounded-lg border border-line-strong bg-panel shadow-float">
      <Tooltip content={t('canvas.zoomIn')} side="right">
        <IconButton size="md" tooltip={false} label={t('canvas.zoomIn')} className="rounded-none border-b border-line text-muted" onClick={() => void flow.zoomIn(viewMotion())}><Plus size={15} aria-hidden /></IconButton>
      </Tooltip>
      <Tooltip content={t('canvas.zoomOut')} side="right">
        <IconButton size="md" tooltip={false} label={t('canvas.zoomOut')} className="rounded-none border-b border-line text-muted" onClick={() => void flow.zoomOut(viewMotion())}><Minus size={15} aria-hidden /></IconButton>
      </Tooltip>
      <Tooltip content={t('canvas.fit')} side="right">
        <IconButton size="md" tooltip={false} label={t('canvas.fit')} className="rounded-none text-muted" onClick={onFit}><Maximize size={14} aria-hidden /></IconButton>
      </Tooltip>
    </div>
  );
}

interface CanvasProps {
  mode: CanvasMode;
  nodes: WfNode[];
  edges: WfEdge[];
  notes?: CanvasNote[];
  catalog: Catalog | undefined;
  issues?: Map<string, number>;
  runSteps?: Map<string, RunStep>;
  runSkipped?: boolean;
  walked?: Set<string>;
  runningEdges?: Set<string>;
  /** The card to keep in sight of the side panel; a new `focusKey` brings it back again. */
  focusId?: string | null;
  focusKey?: number;
  /** Incrementing this smoothly fits the whole graph (e.g. after auto-layout or copilot apply). */
  fitTrigger?: number;
  /** Whether the side panel is open over the right of the canvas. */
  panelOpen?: boolean;
  onNodesChange?: (changes: NodeChange<WfNode>[]) => void;
  onEdgesChange?: (changes: EdgeChange<WfEdge>[]) => void;
  onNodeDragStop?: () => void;
  onConnect?: OnConnect;
  isValidConnection?: (connection: Connection) => boolean;
  onDeleteEdge?: (id: string) => void;
  onInsertOnEdge?: (id: string, type: StepType) => void;
  onQuickConnectStep?: (sourceId: string, sourceHandleId: string | null, type: StepType, position: { x: number; y: number }) => void;
  onChangeNote?: (id: string, patch: Partial<CanvasNote>, coalesceKey?: string) => void;
  onCommitNote?: () => void;
  onDeleteNote?: (id: string) => void;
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
export function Canvas({
  mode,
  nodes,
  edges,
  notes = [],
  catalog,
  issues,
  runSteps,
  runSkipped,
  walked,
  runningEdges,
  focusId,
  focusKey,
  fitTrigger = 0,
  panelOpen = false,
  onNodesChange,
  onEdgesChange,
  onNodeDragStop,
  onConnect,
  isValidConnection,
  onDeleteEdge,
  onInsertOnEdge,
  onQuickConnectStep,
  onChangeNote,
  onCommitNote,
  onDeleteNote,
  onBeforeDelete,
  onDrop,
  children,
}: CanvasProps) {
  const { t } = useTranslation('workflows');
  const flow = useReactFlow<WfNode, WfEdge>();
  const box = useRef<HTMLDivElement>(null);
  const edit = mode === 'edit';
  const connectStartRef = useRef<{ nodeId: string; handleId: string | null; branch?: 'true' | 'false' } | null>(null);
  const quickMenuRef = useRef<HTMLDivElement>(null);
  const [quickMenu, setQuickMenu] = useState<{
    sourceId: string;
    sourceHandleId: string | null;
    branch?: 'true' | 'false';
    x: number;
    y: number;
    flowPosition: { x: number; y: number };
  } | null>(null);

  const handleConnectStart: OnConnectStart = useCallback((_event, params) => {
    setQuickMenu(null);
    if (!edit || !onQuickConnectStep || params.handleType !== 'source' || !params.nodeId) {
      connectStartRef.current = null;
      return;
    }
    const sourceNode = nodes.find(node => node.id === params.nodeId);
    const isCondition = sourceNode?.type === 'step' && sourceNode.data.step.type === 'condition';
    const branch: 'true' | 'false' | undefined = isCondition
      ? (params.handleId === 'false' ? 'false' : 'true')
      : undefined;
    connectStartRef.current = { nodeId: params.nodeId, handleId: params.handleId ?? null, branch };
  }, [edit, onQuickConnectStep, nodes]);

  const handleConnectEnd: OnConnectEnd = useCallback((event, connectionState) => {
    const pending = connectStartRef.current;
    connectStartRef.current = null;
    if (!edit || !onQuickConnectStep || !pending) return;
    if (connectionState.isValid || connectionState.toHandle || connectionState.toNode) return;
    const target = event.target as Element | null;
    if (target?.closest('.react-flow__handle, .react-flow__node')) return;
    const rect = box.current?.getBoundingClientRect();
    if (!rect) return;
    const point = 'changedTouches' in event ? event.changedTouches[0] : event;
    if (!point) return;
    const { clientX, clientY } = point;
    if (clientX < rect.left || clientX > rect.right || clientY < rect.top || clientY > rect.bottom) return;
    const x = Math.max(8, Math.min(clientX - rect.left, Math.max(8, rect.width - 208)));
    const y = Math.max(8, Math.min(clientY - rect.top, Math.max(8, rect.height - 296)));
    const flowPos = flow.screenToFlowPosition({ x: clientX, y: clientY });
    setQuickMenu({
      sourceId: pending.nodeId,
      sourceHandleId: pending.handleId,
      branch: pending.branch,
      x,
      y,
      flowPosition: { x: Math.round(flowPos.x), y: Math.round(flowPos.y - 28) },
    });
  }, [edit, onQuickConnectStep, flow]);

  useEffect(() => {
    if (!edit && quickMenu) setQuickMenu(null);
  }, [edit, quickMenu]);

  useEffect(() => {
    if (!quickMenu) return;
    const onPointerDown = (event: PointerEvent) => {
      if (quickMenuRef.current?.contains(event.target as Node)) return;
      setQuickMenu(null);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.stopPropagation();
        setQuickMenu(null);
      }
    };
    window.addEventListener('pointerdown', onPointerDown, true);
    window.addEventListener('keydown', onKeyDown, true);
    return () => {
      window.removeEventListener('pointerdown', onPointerDown, true);
      window.removeEventListener('keydown', onKeyDown, true);
    };
  }, [quickMenu]);
  // One value for as long as its parts hold still, so dragging a card re-renders that card and not every other one.
  const state = useMemo<CanvasState>(
    () => ({ mode, catalog, issues: issues ?? noIssues, runSteps, runSkipped, walked, runningEdges, onDeleteEdge, onInsertOnEdge }),
    [mode, catalog, issues, runSteps, runSkipped, walked, runningEdges, onDeleteEdge, onInsertOnEdge],
  );
  const colorMode = useColorMode();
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

  // Explicit smooth fit request (after auto-layout or copilot apply).
  const prevFitTrigger = useRef(fitTrigger);
  useEffect(() => {
    if (fitTrigger === prevFitTrigger.current) return;
    prevFitTrigger.current = fitTrigger;
    const frame = requestAnimationFrame(() => fitGraph(flow, box.current, panelOpen ? PANEL_COVER : 0, motionMs('slow')));
    return () => cancelAnimationFrame(frame);
  }, [fitTrigger, flow, panelOpen]);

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
          colorMode={colorMode}
          onNodesChange={onNodesChange}
          onEdgesChange={onEdgesChange}
          onNodeDragStop={onNodeDragStop ? () => onNodeDragStop() : undefined}
          onConnect={onConnect}
          onConnectStart={edit && onQuickConnectStep ? handleConnectStart : undefined}
          onConnectEnd={edit && onQuickConnectStep ? handleConnectEnd : undefined}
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
          <Background variant={BackgroundVariant.Dots} gap={18} size={1} />
          <NotesLayer
            notes={notes}
            readOnly={!edit}
            onChangeNote={onChangeNote}
            onCommitNote={onCommitNote}
            onDeleteNote={onDeleteNote}
          />
          <MiniMap
            pannable zoomable ariaLabel={t('canvas.minimap')} position="bottom-left"
            nodeClassName={node => (node.type === 'trigger' ? 'wf-mm-trigger' : `wf-mm-${(node as StepNode).data.step.type}`)}
            style={{ width: 168, height: 112 }}
          />
        </ReactFlow>
        <ZoomButtons onFit={() => fit(motionMs('slow'))} />
        {quickMenu && edit && onQuickConnectStep && (
          <div
            ref={quickMenuRef}
            role="menu"
            aria-label={t('canvas.quickConnectTitle')}
            style={{ left: quickMenu.x, top: quickMenu.y }}
            className="ui-reveal absolute z-30 w-48 rounded-lg border border-line-strong bg-panel p-1 shadow-float"
          >
            <div className="flex items-center justify-between gap-1.5 px-2 py-1">
              <p className="m-0 text-[11px] font-semibold text-dim">{t('canvas.quickConnectTitle')}</p>
              {quickMenu.branch && (
                <span className={`rounded border border-line bg-bg px-1.5 text-[10px] font-semibold leading-4 ${quickMenu.branch === 'true' ? 'text-ok' : 'text-muted'}`}>
                  {t(`branch.${quickMenu.branch}`)}
                </span>
              )}
            </div>
            <div className="flex flex-col gap-0.5">
              {stepTypes.map(type => (
                <button
                  key={type}
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    const { sourceId, sourceHandleId, flowPosition } = quickMenu;
                    setQuickMenu(null);
                    onQuickConnectStep(sourceId, sourceHandleId, type, flowPosition);
                  }}
                  className="motion-fast flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs font-medium text-fg transition-colors hover:bg-panel-2"
                >
                  <TypeMark type={type} size="sm" />
                  <span>{t(`type.${type}`)}</span>
                </button>
              ))}
            </div>
          </div>
        )}
        {children}
      </div>
    </CanvasContext.Provider>
  );
}

/** The drag payload of a palette entry: the step type. */
export const dragType = 'application/x-picus-step';
