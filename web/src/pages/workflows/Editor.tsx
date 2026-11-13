import { useQueryClient } from '@tanstack/react-query';
import { applyEdgeChanges, applyNodeChanges, ReactFlowProvider, useReactFlow, type Connection, type EdgeChange, type NodeChange } from '@xyflow/react';
import { AlertCircle, ArrowLeft, ChevronLeft, ChevronRight, History } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type ReactElement } from 'react';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { useMe } from '../../lib/session';
import { Badge, Button, ConfirmDialog, EmptyState, IconButton, Spinner, Switch, toast, Tooltip, useKept } from '../../ui';
import { cx } from '../../ui/cx';
import { useCanOperate } from '../actions/parts';
import { useCatalog, useCreateWorkflow, useSaveWorkflow, useSetEnabled, useStartRun, useVersion, useWorkflow, type Definition, type Issue, type Position, type Step, type StepType, type Trigger, type Workflow } from './api';
import { Canvas, dragType } from './Canvas';
import { RefsContext, useRefGroups } from './fields';
import { Inspector, type RunLimits } from './Inspector';
import {
  emptyDefinition, fromFlow, GAP_X, GAP_Y, limits, localIssues, NODE_W, newStep, nextStepId, reaches, stepTypes, toEdge, toFlow, TRIGGER,
  type StepNode, type WfEdge, type WfNode,
} from './model';
import { TypeMark, useIssueText } from './parts';
import { RunDialog, RunsDrawer } from './runs';
import { VersionMenu, VersionView } from './versions';

const snapshot = (name: string, nodes: WfNode[], edges: WfEdge[], runLimits: RunLimits) => JSON.stringify({ name: name.trim(), def: fromFlow(nodes, edges, runLimits) });

/** The value at a field of a step ("args.query" inside its config, "name" on the step itself), to tell which issues an edit touched. */
function valueAt(subject: Step | Trigger | undefined, field: string): string {
  if (!subject) return '';
  const path = field.split('.');
  let value: unknown = 'config' in subject && !(path[0] in subject) ? subject.config : subject;
  for (const key of path) value = value && typeof value === 'object' ? (value as Record<string, unknown>)[key] : undefined;
  return JSON.stringify(value ?? null);
}

/** The step palette: drag a step onto the canvas, or click to add it after the selected card. */
function Palette({ onAdd }: { onAdd: (type: StepType) => void }) {
  const { t } = useTranslation('workflows');
  return (
    <aside aria-label={t('editor.palette')} className="flex w-[164px] shrink-0 flex-col gap-0.5 overflow-y-auto border-r border-panel-2 bg-sidebar px-2.5 py-3">
      <h2 className="m-0 px-2 pb-1.5 text-xs font-semibold text-dim">{t('editor.palette')}</h2>
      {stepTypes.map(type => (
        <Tooltip key={type} content={t(`typeTip.${type}`)} side="right">
          <button
            type="button" draggable
            onDragStart={event => { event.dataTransfer.setData(dragType, type); event.dataTransfer.effectAllowed = 'move'; }}
            onClick={() => onAdd(type)}
            className="wf-palette-item motion-fast flex h-10 cursor-grab items-center gap-2.5 rounded-lg px-2 text-left text-[13px] font-medium text-fg transition-[background-color,transform] hover:bg-panel-2 active:cursor-grabbing"
          >
            <TypeMark type={type} size="sm" />
            {t(`type.${type}`)}
          </button>
        </Tooltip>
      ))}
    </aside>
  );
}

/** Problems that belong to no card (no steps, a loop), and a way to step through the cards that have some. */
function IssuesBar({ issues, onFocus }: { issues: Issue[]; onFocus: (issue: Issue) => void }) {
  const { t } = useTranslation('workflows');
  const text = useIssueText();
  const [index, setIndex] = useState(0);
  const kept = useKept(issues.length ? issues : null) ?? [];
  const graph = kept.filter(issue => !issue.step && !issue.field);
  const located = kept.filter(issue => issue.step || issue.field);
  const go = (delta: number) => {
    const next = (index + delta + located.length) % located.length;
    setIndex(next);
    onFocus(located[next]);
  };
  return (
    <div data-open={issues.length > 0} inert={issues.length === 0} className="wf-rise absolute bottom-4 left-1/2 z-10 flex max-w-[min(560px,calc(100%-8rem))] items-center gap-2 rounded-lg border border-bad-line bg-panel px-3 py-1.5 text-[13px] shadow-xl shadow-black/40">
      <AlertCircle size={15} aria-hidden className="shrink-0 text-bad" />
      <span className="min-w-0 truncate text-bad-text">{graph.length ? graph.map(text).join(' · ') : t('editor.issueCount', { count: kept.length })}</span>
      {located.length > 0 && (
        <span className="flex shrink-0 items-center">
          {graph.length > 0 && <span className="mr-1 text-xs text-dim">{t('editor.issueCount', { count: located.length })}</span>}
          <IconButton label={t('editor.prevIssue')} onClick={() => go(-1)}><ChevronLeft size={15} aria-hidden /></IconButton>
          <IconButton label={t('editor.nextIssue')} onClick={() => go(1)}><ChevronRight size={15} aria-hidden /></IconButton>
        </span>
      )}
    </div>
  );
}

function EditorBody({ workflow, workflowID }: { workflow: Workflow | null; workflowID: number | null }) {
  const { t } = useTranslation('workflows');
  const navigate = useNavigate();
  const client = useQueryClient();
  const flow = useReactFlow<WfNode, WfEdge>();
  const canOperate = useCanOperate();
  const isAdmin = useMe().data?.role === 'admin';
  const catalog = useCatalog();
  const create = useCreateWorkflow();
  const update = useSaveWorkflow(workflowID);
  const setEnabled = useSetEnabled();
  const startRun = useStartRun(workflowID);

  // The draft starts from the saved definition once; later fetches of the workflow do not overwrite edits.
  const [initial] = useState(() => {
    const def = workflow?.definition ?? emptyDefinition();
    const flowState = toFlow(def);
    const runLimits = { max_concurrent: def.max_concurrent, dedupe_minutes: def.dedupe_minutes };
    const name = workflow?.name ?? t('editor.newName');
    return { ...flowState, runLimits, name, baseline: snapshot(name, flowState.nodes, flowState.edges, runLimits) };
  });
  const [nodes, setNodes] = useState<WfNode[]>(initial.nodes);
  const [edges, setEdges] = useState<WfEdge[]>(initial.edges);
  const [name, setName] = useState(initial.name);
  const [runLimits, setRunLimits] = useState<RunLimits>(initial.runLimits);
  const [baseline, setBaseline] = useState(initial.baseline);
  const [issues, setIssues] = useState<Issue[]>([]);
  const [nameBad, setNameBad] = useState(0);
  const [runsOpen, setRunsOpen] = useState(false);
  const [runDialog, setRunDialog] = useState<{ key: number; open: boolean } | null>(null);
  const [leaving, setLeaving] = useState(false);
  const [viewing, setViewing] = useState<number | null>(null);
  const version = useVersion(workflowID ?? 0, workflowID === null ? null : viewing);
  const nameField = useRef<HTMLInputElement>(null);
  const box = useRef<HTMLDivElement>(null);

  const readOnly = !canOperate;
  const dirty = snapshot(name, nodes, edges, runLimits) !== baseline;
  const saved = workflowID !== null;
  const enabled = !!workflow?.enabled;
  const canSave = canOperate && (!enabled || isAdmin);
  const definition = useMemo(() => fromFlow(nodes, edges, runLimits), [nodes, edges, runLimits]);
  const trigger = definition.trigger;

  // Leaving the page with unsaved edits asks the browser to confirm.
  useEffect(() => {
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [dirty]);

  const selectedNodes = nodes.filter(node => node.selected);
  const selected = selectedNodes.length === 1 ? selectedNodes[0] : null;
  const panelNode = useKept(selected);
  const shownNode = panelNode ? nodes.find(node => node.id === panelNode.id) ?? panelNode : null;
  const refGroups = useRefGroups(trigger, definition.steps, definition.edges, shownNode ? shownNode.id : null);

  const issueCounts = useMemo(() => {
    const ids = new Set(nodes.map(node => node.id));
    const counts = new Map<string, number>();
    for (const issue of issues) {
      const id = issue.step || (issue.field ? TRIGGER : '');
      if (id && ids.has(id)) counts.set(id, (counts.get(id) ?? 0) + 1);
    }
    return counts;
  }, [issues, nodes]);
  const liveIssues = issues.filter(issue => !issue.step || nodes.some(node => node.id === issue.step));

  const selectOnly = useCallback((id: string | null) => setNodes(current => current.map(node => (node.selected === (node.id === id) ? node : { ...node, selected: node.id === id }))), []);

  /** Opens a card and brings it into view beside the panel, even when it already was the open one. */
  const [focusKey, setFocusKey] = useState(0);
  const focusNode = useCallback((id: string) => {
    selectOnly(id);
    setFocusKey(key => key + 1);
  }, [selectOnly]);

  // The keyboard deletes cards only while the canvas has focus: Backspace in a menu or a field of the panel is not for it.
  const explicitDelete = useRef(false);
  const onBeforeDelete = useCallback(async () => {
    if (explicitDelete.current) { explicitDelete.current = false; return true; }
    const active = document.activeElement;
    return !active || active === document.body || !!active.closest('.react-flow');
  }, []);

  const focusIssue = (issue: Issue) => {
    if (issue.step) focusNode(issue.step);
    else if (issue.field) focusNode(TRIGGER);
  };

  const showIssues = (list: Issue[]) => {
    setIssues(list);
    toast({ title: t('editor.invalid', { count: list.length }), tone: 'bad' });
    const first = list.find(issue => issue.step || issue.field);
    if (first) focusIssue(first);
  };

  // ——— Editing ———

  const onNodesChange = useCallback((changes: NodeChange<WfNode>[]) => setNodes(current => applyNodeChanges(changes, current)), []);
  const onEdgesChange = useCallback((changes: EdgeChange<WfEdge>[]) => {
    setEdges(current => applyEdgeChanges(changes, current));
    if (changes.some(change => change.type === 'remove')) setIssues(current => current.filter(issue => issue.code !== 'cycle' && issue.code !== 'unreachable'));
  }, []);

  const isValidConnection = useCallback((connection: Connection) => {
    const { source, target } = connection;
    if (!source || !target || source === target || target === TRIGGER) return false;
    if (edges.some(edge => edge.source === source && edge.target === target)) return false;
    // A connection from target back to source would close a loop.
    return !reaches(edges.map(edge => ({ from: edge.source, to: edge.target })), target, source);
  }, [edges]);

  const onConnect = useCallback((connection: Connection) => {
    if (!isValidConnection(connection)) return;
    const source = nodes.find(node => node.id === connection.source);
    const condition = source?.type === 'step' && source.data.step.type === 'condition';
    const branch = condition ? (connection.sourceHandle === 'false' ? 'false' : 'true') : undefined;
    setEdges(current => [...current, toEdge({ from: connection.source, to: connection.target, branch })]);
    setIssues(current => current.filter(issue => issue.code !== 'unreachable' && issue.code !== 'no_steps'));
  }, [isValidConnection, nodes]);

  /** Loads a saved version into the draft; it takes effect only once saved. */
  const restore = (def: Definition) => {
    const next = toFlow(def);
    setNodes(next.nodes);
    setEdges(next.edges);
    setRunLimits({ max_concurrent: def.max_concurrent, dedupe_minutes: def.dedupe_minutes });
    setIssues([]);
    setViewing(null);
    toast({ title: t('versions.restored', { version: viewing }), tone: 'ok' });
  };

  const deleteEdge = useCallback((id: string) => setEdges(current => current.filter(edge => edge.id !== id)), []);

  /** Adds a step: where it was dropped, or after the selected card (and connected to it). */
  const addStep = (type: StepType, at?: Position) => {
    const id = nextStepId(type, nodes.map(node => node.id));
    const anchor = at ? null : selected ?? nodes.find(node => node.id === TRIGGER) ?? null;
    let position: Position;
    if (at) position = at;
    else if (anchor) {
      position = { x: anchor.position.x + GAP_X, y: anchor.position.y };
      // Step down until the spot is free.
      while (nodes.some(node => Math.abs(node.position.x - position.x) < NODE_W && Math.abs(node.position.y - position.y) < GAP_Y * 0.6)) position = { ...position, y: position.y + GAP_Y };
    } else position = { x: 0, y: 0 };
    const node: StepNode = { id, type: 'step', position, data: { step: newStep(type, id, t(`type.${type}`), position) }, selected: true };
    setNodes(current => [...current.map(item => (item.selected ? { ...item, selected: false } : item)), node]);
    // Connect from the card it was added after; a condition's first free way out is "yes", then "no".
    if (anchor && !at && nodes.length <= limits.steps) {
      const fromCondition = anchor.type === 'step' && anchor.data.step.type === 'condition';
      const branch = fromCondition ? (edges.some(edge => edge.source === anchor.id && edge.data?.branch === 'true') ? 'false' : 'true') : undefined;
      setEdges(current => [...current, toEdge({ from: anchor.id, to: id, branch })]);
    }
    setIssues(current => current.filter(issue => issue.code !== 'no_steps'));
  };

  const onDrop = (event: DragEvent<HTMLDivElement>) => {
    const type = event.dataTransfer.getData(dragType) as StepType;
    if (!stepTypes.includes(type)) return;
    event.preventDefault();
    const point = flow.screenToFlowPosition({ x: event.clientX, y: event.clientY });
    addStep(type, { x: Math.round(point.x - NODE_W / 2), y: Math.round(point.y - 28) });
  };

  /** An edit to the open card: the issues of the fields it changed are taken as dealt with. */
  const changeNode = (id: string, next: Step | Trigger, before: Step | Trigger) => {
    setNodes(current => current.map(node => {
      if (node.id !== id) return node;
      return node.type === 'trigger' ? { ...node, data: { trigger: next as Trigger } } : { ...node, data: { step: next as Step } };
    }));
    const stepKey = id === TRIGGER ? '' : id;
    setIssues(current => current.filter(issue => issue.step !== stepKey || !issue.field || valueAt(before, issue.field) === valueAt(next, issue.field)));
  };

  const deleteNode = (id: string) => { explicitDelete.current = true; void flow.deleteElements({ nodes: [{ id }] }); };

  // ——— Saving and running ———

  const save = () => {
    if (!canSave || create.isPending || update.isPending) return;
    const trimmed = name.trim();
    if (!trimmed || [...trimmed].length > limits.name) {
      setNameBad(count => count + 1);
      nameField.current?.focus();
      return;
    }
    const local = localIssues(definition, catalog.data);
    if (local.length) { showIssues(local); return; }
    const input = { name: trimmed, description: workflow?.description ?? '', definition };
    const after = snapshot(name, nodes, edges, runLimits);
    const handlers = {
      onSuccess: (result: Workflow) => {
        setBaseline(after);
        setIssues([]);
        client.setQueryData<Workflow>(['workflows', 'one', result.id], { ...result, definition: result.definition ?? definition });
        const changed = !workflow || result.version !== workflow.version;
        toast({ title: changed ? t('editor.savedVersion', { version: result.version }) : t('editor.saved'), tone: 'ok' });
        if (!saved) navigate(`/workflows/${result.id}`, { replace: true, state: { created: true } });
      },
      onError: (error: Error) => {
        if (error instanceof ApiError && error.code === 'workflows.invalid' && Array.isArray(error.details?.issues)) showIssues(error.details.issues as Issue[]);
        else if (error instanceof ApiError && (error.code === 'workflows.name_required' || error.code === 'workflows.name_too_long')) {
          setNameBad(count => count + 1);
          toast({ title: error.message, tone: 'bad' });
        } else toast({ title: t('editor.saveFailed'), description: error.message, tone: 'bad' });
      },
    };
    if (saved) update.mutate(input, handlers);
    else create.mutate(input, handlers);
  };

  // Ctrl/Cmd + S saves.
  const saveRef = useRef(save);
  saveRef.current = save;
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') { event.preventDefault(); saveRef.current(); }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  // The saved version's trigger decides what a manual run asks for.
  const savedTrigger = workflow?.definition?.trigger ?? workflow?.trigger;
  const runInputs = savedTrigger?.type === 'manual' ? savedTrigger.inputs ?? [] : [];
  const runAsks = runInputs.length > 0 || savedTrigger?.type === 'incident';
  const start = (input: { inputs: Record<string, string>; incident_id?: number }) => {
    startRun.mutate(input, {
      onSuccess: run => navigate(`/workflows/${run.workflow_id || workflowID}/runs/${run.id}`),
      onError: error => { if (!runDialog?.open) toast({ title: t('editor.runFailed'), description: error.message, tone: 'bad' }); },
    });
  };
  const run = () => {
    if (!saved) return;
    startRun.reset();
    if (runAsks) setRunDialog({ key: Date.now(), open: true });
    else start({ inputs: {} });
  };

  const back = () => (dirty && canOperate ? setLeaving(true) : navigate('/workflows'));

  const primarySave = dirty || !saved;
  const saveButton = (
    <Button variant={primarySave ? 'primary' : 'secondary'} disabled={!canSave || create.isPending || update.isPending} onClick={save}>
      {(create.isPending || update.isPending) && <Spinner />}{t('editor.save')}
    </Button>
  );
  const runButton = (
    <Button variant={primarySave ? 'secondary' : 'primary'} disabled={!saved || !canOperate || startRun.isPending} onClick={run}>
      {startRun.isPending && !runDialog?.open && <Spinner />}{t('editor.run')}
    </Button>
  );
  const blocked = (button: ReactElement, reason: string | null) =>
    reason ? <Tooltip content={reason}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{button}</span></Tooltip> : button;

  return (
    <div className="flex h-full min-h-[560px] flex-col">
      <header className="flex shrink-0 flex-wrap items-center gap-x-2.5 gap-y-2 border-b border-panel-2 px-5 py-2.5">
        <IconButton label={t('editor.back')} onClick={back} className="size-8"><ArrowLeft size={16} aria-hidden /></IconButton>
        <input
          ref={nameField} key={nameBad} aria-label={t('form.name')} value={name} readOnly={readOnly} maxLength={limits.name}
          onChange={event => { setName(event.target.value); if (nameBad) setNameBad(0); }}
          placeholder={t('editor.namePlaceholder')} data-quiet-focus aria-invalid={nameBad > 0 || undefined}
          className={cx(
            'motion-fast h-8 min-w-24 max-w-[min(520px,40vw)] [field-sizing:content] rounded-md border border-transparent bg-transparent px-1.5 text-base font-semibold text-fg transition-colors placeholder:text-dim hover:border-line-strong focus-visible:border-accent-fg focus-visible:bg-bg aria-invalid:border-bad read-only:hover:border-transparent',
            nameBad > 0 && 'ui-shake',
          )}
        />
        {workflow && <VersionMenu workflowID={workflow.id} current={workflow.version} viewing={viewing} onView={version => { setViewing(version === workflow.version && !dirty ? null : version); }} />}
        {workflow?.builtin && <Badge tone="accent">{t('list.builtin')}</Badge>}
        {workflow && savedTrigger && savedTrigger.type !== 'manual' && (
          isAdmin ? (
            <label className="ml-1 inline-flex cursor-pointer items-center gap-2 text-[13px] text-muted">
              <Switch
                checked={enabled} disabled={setEnabled.isPending}
                onCheckedChange={next => setEnabled.mutate({ id: workflow.id, enabled: next }, {
                  onSuccess: () => toast({ title: t(next ? 'list.enabledToast' : 'list.disabledToast', { name: workflow.name }), tone: 'ok' }),
                  onError: error => toast({ title: t('list.toggleFailed'), description: error.message, tone: 'bad' }),
                })}
              />
              {t(enabled ? 'status.enabled' : 'status.disabled')}
            </label>
          ) : <Badge tone={enabled ? 'ok' : 'neutral'}>{t(enabled ? 'status.enabled' : 'status.disabled')}</Badge>
        )}
        {dirty && canOperate && (
          <span className="ui-reveal inline-flex items-center gap-1.5 text-xs text-dim">
            <span aria-hidden className="size-1.5 rounded-full bg-warn" />{t('editor.unsaved')}
          </span>
        )}
        <span className="ml-auto flex items-center gap-2">
          <Button disabled={!saved} onClick={() => setRunsOpen(true)}><History size={14} aria-hidden />{t('editor.runs')}</Button>
          {canOperate && blocked(saveButton, canSave ? null : t('editor.enabledNeedsAdmin'))}
          {canOperate && blocked(runButton, saved ? null : t('editor.saveFirst'))}
        </span>
      </header>

      {catalog.isError && (
        <div role="alert" className="flex shrink-0 items-center gap-2 border-b border-bad-line bg-bad-soft px-5 py-1.5 text-[13px] text-bad-text">
          {t('editor.catalogFailed')}<span className="text-xs text-muted">{catalog.error.message}</span>
          <Button size="sm" className="ml-auto" onClick={() => void catalog.refetch()}>{t('retry')}</Button>
        </div>
      )}

      <div className="relative flex min-h-0 flex-1">
        {canOperate && viewing === null && <Palette onAdd={type => addStep(type)} />}
        <div ref={box} className="relative min-w-0 flex-1 overflow-hidden">
          {viewing !== null && (
            version.data?.definition ? (
              <VersionView
                key={viewing} version={version.data} definition={version.data.definition} catalog={catalog.data} current={false}
                onClose={() => setViewing(null)} onRestore={() => restore(version.data!.definition!)}
              />
            ) : (
              <div className="grid h-full place-items-center">
                {version.isError ? <EmptyState tone="bad" title={t('versions.failed')} action={<Button size="sm" onClick={() => setViewing(null)}>{t('versions.back')}</Button>}>{version.error.message}</EmptyState> : <Spinner size={18} />}
              </div>
            )
          )}
          {viewing === null && <>
          <Canvas
            mode={readOnly ? 'view' : 'edit'} nodes={nodes} edges={edges} catalog={catalog.data} issues={issueCounts}
            focusId={selected?.id} focusKey={focusKey} panelOpen={!!selected}
            onNodesChange={onNodesChange} onEdgesChange={onEdgesChange} onConnect={onConnect} isValidConnection={isValidConnection}
            onDeleteEdge={deleteEdge} onDrop={onDrop} onBeforeDelete={onBeforeDelete}
          >
            <IssuesBar issues={liveIssues} onFocus={focusIssue} />
          </Canvas>
          <aside
            aria-label={t('editor.panel')} data-open={!!selected} inert={!selected}
            onKeyDown={event => {
              // Keys typed in the panel are not the canvas's: Backspace there must not delete the card.
              if (event.key === 'Backspace' || event.key === 'Delete') event.stopPropagation();
              if (event.key === 'Escape' && event.currentTarget.contains(event.target as Node)) selectOnly(null);
            }}
            className="wf-panel absolute bottom-3 right-3 top-3 z-20 flex w-[min(380px,calc(100%-24px))] flex-col overflow-hidden rounded-xl border border-line-strong bg-panel shadow-2xl shadow-black/50"
          >
            {shownNode && (
              <RefsContext.Provider value={refGroups}>
                <Inspector
                  node={shownNode} catalog={catalog.data} readOnly={readOnly}
                  issues={issues.filter(issue => (shownNode.id === TRIGGER ? !issue.step && !!issue.field : issue.step === shownNode.id))}
                  limitsValue={runLimits} onLimits={setRunLimits}
                  onStep={step => changeNode(shownNode.id, step, shownNode.type === 'step' ? shownNode.data.step : step)}
                  onTrigger={next => changeNode(TRIGGER, next, shownNode.type === 'trigger' ? shownNode.data.trigger : next)}
                  onDelete={() => deleteNode(shownNode.id)}
                  onClose={() => selectOnly(null)}
                />
              </RefsContext.Provider>
            )}
          </aside>
          </>}
        </div>
      </div>

      <RunsDrawer workflowID={workflowID} open={runsOpen} onClose={() => setRunsOpen(false)} />
      {runDialog && (
        <RunDialog
          key={runDialog.key} open={runDialog.open} inputs={runInputs} incident dirty={dirty}
          pending={startRun.isPending} error={startRun.error}
          onClose={() => setRunDialog({ ...runDialog, open: false })} onRun={start}
        />
      )}
      <ConfirmDialog
        open={leaving} onOpenChange={setLeaving} title={t('editor.discardTitle')} confirm={t('editor.discard')}
        onConfirm={() => { setLeaving(false); navigate('/workflows'); }}
      >
        {t('editor.discardText')}
      </ConfirmDialog>
    </div>
  );
}

/** `/workflows/new` and `/workflows/:id`: the graph editor. A new workflow keeps its editor when its first save gives it an id. */
export function EditorPage() {
  const { t } = useTranslation('workflows');
  const { id = 'new' } = useParams();
  const location = useLocation();
  const navigate = useNavigate();
  const workflowID = id === 'new' ? null : Number(id) || null;
  const workflow = useWorkflow(workflowID);
  const session = useRef(id);
  if (session.current !== id && !(location.state as { created?: boolean } | null)?.created) session.current = id;

  if (workflowID !== null && workflow.isPending) {
    return (
      <div aria-hidden className="flex h-full flex-col">
        <div className="flex h-[53px] items-center gap-3 border-b border-panel-2 px-5"><span className="ui-skeleton h-5 w-56 rounded" /></div>
        <div className="flex min-h-0 flex-1"><div className="w-[200px] border-r border-panel-2 bg-sidebar" /><div className="grid flex-1 place-items-center"><Spinner size={18} /></div></div>
      </div>
    );
  }
  if (workflowID !== null && workflow.isError) {
    const missing = workflow.error instanceof ApiError && workflow.error.status === 404;
    return (
      <div className="px-7 py-5">
        <EmptyState
          tone={missing ? 'neutral' : 'bad'} title={missing ? t('editor.notFound') : t('editor.loadFailed')}
          action={missing ? <Button size="sm" onClick={() => navigate('/workflows')}>{t('editor.back')}</Button> : <Button size="sm" onClick={() => void workflow.refetch()}>{t('retry')}</Button>}
        >
          {missing ? undefined : workflow.error.message}
        </EmptyState>
      </div>
    );
  }
  return (
    <ReactFlowProvider>
      <EditorBody key={session.current} workflow={workflow.data ?? null} workflowID={workflowID} />
    </ReactFlowProvider>
  );
}

