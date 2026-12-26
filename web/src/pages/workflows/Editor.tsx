import { useQueryClient } from '@tanstack/react-query';
import { applyEdgeChanges, applyNodeChanges, ReactFlowProvider, useReactFlow, type Connection, type EdgeChange, type NodeChange } from '@xyflow/react';
import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { useLeaveGuard } from '../../lib/leave';
import { useCanOperate, useIsAdmin } from '../../lib/session';
import { Button, EmptyState, Spinner, toast, useKept } from '../../ui';
import { usePageLabels } from '../reports/labels';
import type { PageTemplate } from '../reports/types';
import {
  useCatalog, useCreateWorkflow, useSaveWorkflow, useSetEnabled, useStartRun, useVersion, useWorkflow,
  type CanvasNote, type CopilotResponse, type Definition, type Issue, type ManualRunInput, type Position, type Step, type StepOf, type StepType, type Template, type TestStepResponse, type Trigger, type Workflow, type WorkflowInput,
} from './api';
import { Canvas, dragType } from './Canvas';
import { CanvasToolbar } from './CanvasToolbar';
import { AddStepMenu, buildNewNote, draftOf, EditorHeader, EditorLoadState, EditorOverlays, focusInside, IssuesBar, nodeElement, Palette, useEditorShortcuts, valueAt } from './EditorChrome';
import { RefsContext, useRefGroups, type CachedStepTest } from './fields';
import { useHistoryStack } from './history';
import { Inspector, type RunLimits } from './Inspector';
import { autoLayoutGraph } from './layout';
import {
  connectNewStepFromHandle, contentOf, duplicateSelection, emptyDefinition, fromFlow, GAP_X, GAP_Y, limits, localIssues, NODE_W, newStep, nextStepId, normalized, reaches, retainedStepTests, sameRevision, scaffoldPageQueries, spliceStepOnEdge, stepTypes, toEdge, toFlow, TRIGGER,
  type StepNode, type WfEdge, type WfNode,
} from './model';
import { RefreshWarning, useWorkflowReportTemplates } from './parts';
import { VersionView } from './versions';

/** What has changed since the last save, marked as it happens rather than found by comparing the whole definition on every render. */
interface Edits { content: boolean; layout: boolean; name: boolean }
const clean: Edits = { content: false, layout: false, name: false };

interface GraphSnapshot {
  nodes: WfNode[];
  edges: WfEdge[];
  notes: CanvasNote[];
  runLimits: RunLimits;
}

function EditorBody({
  query,
  workflowID,
  template,
  copilotDraft,
}: {
  query: ReturnType<typeof useWorkflow>;
  workflowID: number | null;
  template: Template | null;
  copilotDraft: CopilotResponse | null;
}) {
  const workflow = query.data ?? null;
  const unavailable = query.isError || query.isPaused;
  const { t } = useTranslation('workflows');
  const { resolveLabel } = usePageLabels();
  const navigate = useNavigate();
  const client = useQueryClient();
  const flow = useReactFlow<WfNode, WfEdge>();
  const [params, setParams] = useSearchParams();
  const canOperate = useCanOperate();
  const isAdmin = useIsAdmin();
  const catalog = useCatalog();
  const reportTemplates = useWorkflowReportTemplates();
  const create = useCreateWorkflow();
  const update = useSaveWorkflow(workflowID);
  const setEnabled = useSetEnabled();
  const startRun = useStartRun(workflowID);

  // The draft: from the saved definition, or a copilot draft, or a template, or blank.
  const [initial] = useState(() => draftOf(
    workflow?.definition ?? copilotDraft?.definition ?? template?.definition ?? emptyDefinition(),
    workflow?.name ?? copilotDraft?.name ?? template?.name ?? t('editor.newName'),
    workflow?.description ?? copilotDraft?.description ?? template?.description ?? '',
  ));
  const [nodes, setNodes] = useState<WfNode[]>(initial.nodes);
  const [edges, setEdges] = useState<WfEdge[]>(initial.edges);
  const [notes, setNotes] = useState<CanvasNote[]>(initial.notes);
  const [name, setName] = useState(initial.name);
  const [description, setDescription] = useState(initial.description);
  const [runLimits, setRunLimits] = useState<RunLimits>(initial.runLimits);
  const [base, setBase] = useState({ version: workflow?.version ?? 0, updatedAt: workflow?.updated_at ?? '' });
  const [edits, setEdits] = useState<Edits>(template || copilotDraft ? { ...clean, content: true } : clean);
  const [issues, setIssues] = useState<Issue[]>(copilotDraft?.issues ?? []);
  const [nameBad, setNameBad] = useState(0);
  const [runsOpen, setRunsOpen] = useState(false);
  const [runDialog, setRunDialog] = useState<{ key: number; open: boolean; version: number; inputs: string[]; incident: boolean } | null>(null);
  const [enabling, setEnabling] = useState(false);
  const [review, setReview] = useState<{ kind: 'enabled' | 'overwrite'; workflow: Workflow } | null>(null);
  const [searchOpen, setSearchOpen] = useState(false);
  const [copilotOpen, setCopilotOpen] = useState(false);
  const [testingStepId, setTestingStepId] = useState<string | null>(null);
  const [fitTrigger, setFitTrigger] = useState(0);
  const viewing = workflowID !== null && params.has('version') ? Number(params.get('version')) : null;
  const version = useVersion(workflowID ?? 0, workflowID === null ? null : viewing);
  const nameField = useRef<HTMLInputElement>(null);
  const panel = useRef<HTMLElement>(null);

  const history = useHistoryStack<GraphSnapshot>({
    nodes: initial.nodes,
    edges: initial.edges,
    notes: initial.notes,
    runLimits: initial.runLimits,
  });

  const graphRef = useRef<GraphSnapshot>({ nodes, edges, notes, runLimits });
  graphRef.current = { nodes, edges, notes, runLimits };

  const editRevision = useRef(0);
  const mark = useCallback((kind: keyof Edits) => {
    editRevision.current++;
    setEdits(current => (current[kind] ? current : { ...current, [kind]: true }));
  }, []);
  const readOnly = !canOperate;
  const dirty = edits.content || edits.layout || edits.name;
  const saved = workflowID !== null;
  const enabled = !!workflow?.enabled;
  const ready = !saved || (query.isFetchedAfterMount && !unavailable);
  const canSave = canOperate && ready && (!enabled || isAdmin);
  if (review && (!canSave || viewing !== null || !sameRevision(review.workflow, workflow))) setReview(null);
  const definition = useMemo(() => fromFlow(nodes, edges, { ...runLimits, notes }), [nodes, edges, runLimits, notes]);
  const trigger = definition.trigger;
  const [tested, setTested] = useState<{ draft: Definition; results: Record<string, CachedStepTest> } | null>(null);
  const testCache = tested?.results ?? {};
  if (tested && tested.draft !== definition) {
    const results = retainedStepTests(tested.results, tested.draft, definition);
    setTested(Object.keys(results).length ? { draft: definition, results } : null);
  }

  // Someone saved a newer version (seen on a refetch): a draft with nothing unsaved follows it; one with edits keeps them, and saving asks first.
  const newer = !!workflow && (workflow.version !== base.version || workflow.updated_at !== base.updatedAt);
  if (workflow?.definition && newer && !dirty) {
    const next = draftOf(workflow.definition, workflow.name, workflow.description);
    setBase({ version: workflow.version, updatedAt: workflow.updated_at });
    setNodes(next.nodes);
    setEdges(next.edges);
    setNotes(next.notes);
    setName(next.name);
    setDescription(next.description);
    setRunLimits(next.runLimits);
    setIssues([]);
    history.reset({ nodes: next.nodes, edges: next.edges, notes: next.notes, runLimits: next.runLimits });
  }

  const leave = useLeaveGuard(dirty && canOperate);

  const selectedNodes = nodes.filter(node => node.selected);
  const selectedStepsCount = selectedNodes.filter(node => node.type === 'step').length;
  const selected = selectedNodes.length === 1 ? selectedNodes[0] : null;
  const panelNode = useKept(selected);
  const shownNode = panelNode ? nodes.find(node => node.id === panelNode.id) ?? panelNode : null;
  const refGroups = useRefGroups(trigger, definition.steps, definition.edges, shownNode ? shownNode.id : null, testCache);
  const testingStep = testingStepId ? definition.steps.find(s => s.id === testingStepId) ?? null : null;

  const nodeIDs = nodes.map(node => node.id).join('\n');
  const issueCounts = useMemo(() => {
    const ids = new Set(nodeIDs.split('\n'));
    const counts = new Map<string, number>();
    for (const issue of issues) {
      const id = issue.step || (issue.field ? TRIGGER : '');
      if (id && ids.has(id)) counts.set(id, (counts.get(id) ?? 0) + 1);
    }
    return counts;
  }, [issues, nodeIDs]);
  const liveIssues = useMemo(() => {
    const ids = new Set(nodeIDs.split('\n'));
    return issues.filter(issue => !issue.step || ids.has(issue.step));
  }, [issues, nodeIDs]);

  const selectOnly = useCallback((id: string | null) => setNodes(current => current.map(node => (node.selected === (node.id === id) ? node : { ...node, selected: node.id === id }))), []);

  const [focusKey, setFocusKey] = useState(0);
  const focusNode = useCallback((id: string) => {
    selectOnly(id);
    setFocusKey(key => key + 1);
  }, [selectOnly]);

  const selectedID = selected?.id ?? null;
  useEffect(() => {
    if (!selectedID) return;
    const frame = requestAnimationFrame(() => focusInside(panel.current));
    return () => cancelAnimationFrame(frame);
  }, [selectedID]);
  const closePanel = () => {
    const id = selectedID;
    selectOnly(null);
    if (id) requestAnimationFrame(() => nodeElement(id)?.focus({ preventScroll: true }));
  };

  const explicitDelete = useRef(false);
  const onBeforeDelete = useCallback(async () => {
    // React Flow emits separate edge and node removals for a single delete.
    history.breakCoalesce();
    if (explicitDelete.current) { explicitDelete.current = false; return true; }
    const active = document.activeElement;
    return !active || active === document.body || !!active.closest('.react-flow');
  }, [history.breakCoalesce]);

  const focusIssue = (issue: Issue) => {
    if (issue.step) focusNode(issue.step);
    else if (issue.field) focusNode(TRIGGER);
  };

  const showIssues = (list: Issue[]) => {
    setIssues(list);
    const first = list.find(issue => issue.step || issue.field);
    if (first) focusIssue(first);
  };

  // ——— History & Graph Mutations ———

  const commitGraph = useCallback((next: Partial<GraphSnapshot>, editKind: keyof Edits, coalesceKey?: string) => {
    const snapshot: GraphSnapshot = {
      nodes: next.nodes ?? graphRef.current.nodes,
      edges: next.edges ?? graphRef.current.edges,
      notes: next.notes ?? graphRef.current.notes,
      runLimits: next.runLimits ?? graphRef.current.runLimits,
    };
    graphRef.current = snapshot;
    if (next.nodes !== undefined) setNodes(next.nodes);
    if (next.edges !== undefined) setEdges(next.edges);
    if (next.notes !== undefined) setNotes(next.notes);
    if (next.runLimits !== undefined) setRunLimits(next.runLimits);
    history.record(snapshot, coalesceKey);
    mark(editKind);
  }, [history, mark]);

  const applyUndo = useCallback(() => {
    const prev = history.undo();
    if (!prev) return;
    graphRef.current = prev;
    setNodes(prev.nodes);
    setEdges(prev.edges);
    setNotes(prev.notes);
    setRunLimits(prev.runLimits);
    mark('content');
  }, [history, mark]);

  const applyRedo = useCallback(() => {
    const next = history.redo();
    if (!next) return;
    graphRef.current = next;
    setNodes(next.nodes);
    setEdges(next.edges);
    setNotes(next.notes);
    setRunLimits(next.runLimits);
    mark('content');
  }, [history, mark]);

  const onNodesChange = useCallback((changes: NodeChange<WfNode>[]) => {
    const nextNodes = applyNodeChanges(changes, graphRef.current.nodes);
    graphRef.current = { ...graphRef.current, nodes: nextNodes };
    setNodes(nextNodes);
    if (changes.some(change => change.type === 'remove')) {
      history.record(graphRef.current, 'delete');
      mark('content');
    } else if (changes.some(change => change.type === 'position' && change.position)) {
      history.record(graphRef.current, 'node-drag');
      mark('layout');
    }
  }, [history, mark]);

  const onEdgesChange = useCallback((changes: EdgeChange<WfEdge>[]) => {
    const nextEdges = applyEdgeChanges(changes, graphRef.current.edges);
    graphRef.current = { ...graphRef.current, edges: nextEdges };
    setEdges(nextEdges);
    if (changes.some(change => change.type === 'remove')) {
      history.record(graphRef.current, 'delete');
      mark('content');
      setIssues(current => current.filter(issue => issue.code !== 'cycle' && issue.code !== 'unreachable'));
    }
  }, [history, mark]);

  const isValidConnection = useCallback((connection: Connection) => {
    const { source, target } = connection;
    if (!source || !target || source === target || target === TRIGGER) return false;
    if (edges.some(edge => edge.source === source && edge.target === target)) return false;
    return !reaches(edges.map(edge => ({ from: edge.source, to: edge.target })), target, source);
  }, [edges]);

  const onConnect = useCallback((connection: Connection) => {
    if (!isValidConnection(connection)) return;
    const source = graphRef.current.nodes.find(node => node.id === connection.source);
    const condition = source?.type === 'step' && source.data.step.type === 'condition';
    const branch = condition ? (connection.sourceHandle === 'false' ? 'false' : 'true') : undefined;
    const nextEdges = [...graphRef.current.edges, toEdge({ from: connection.source, to: connection.target, branch })];
    commitGraph({ edges: nextEdges }, 'content');
    setIssues(current => current.filter(issue => issue.code !== 'unreachable' && issue.code !== 'no_steps'));
  }, [isValidConnection, commitGraph]);

  const deleteEdge = useCallback((id: string) => {
    commitGraph({ edges: graphRef.current.edges.filter(edge => edge.id !== id) }, 'content');
  }, [commitGraph]);

  const insertOnEdge = useCallback((edgeId: string, type: StepType) => {
    const result = spliceStepOnEdge(graphRef.current.nodes, graphRef.current.edges, edgeId, type, t(`type.${type}`));
    if (!result) return;
    commitGraph({ nodes: result.nodes, edges: result.edges }, 'content');
    setIssues(current => current.filter(issue => issue.code !== 'no_steps'));
    setFocusKey(k => k + 1);
  }, [commitGraph, t]);

  const quickConnectStep = useCallback((sourceId: string, sourceHandleId: string | null, type: StepType, position: Position) => {
    const result = connectNewStepFromHandle(
      graphRef.current.nodes,
      graphRef.current.edges,
      sourceId,
      sourceHandleId,
      type,
      t(`type.${type}`),
      position,
    );
    if (!result) return;
    commitGraph({ nodes: result.nodes, edges: result.edges }, 'content');
    setIssues(current => current.filter(issue => issue.code !== 'no_steps' && issue.code !== 'unreachable'));
    setFocusKey(k => k + 1);
  }, [commitGraph, t]);

  const handleAutoLayout = useCallback(() => {
    const laidOut = autoLayoutGraph(graphRef.current.nodes, graphRef.current.edges);
    commitGraph({ nodes: laidOut }, 'layout');
    setFitTrigger(n => n + 1);
  }, [commitGraph]);

  const handleDuplicate = useCallback(() => {
    const ids = graphRef.current.nodes.filter(n => n.selected && n.type === 'step').map(n => n.id);
    if (ids.length === 0) return;
    const result = duplicateSelection(graphRef.current.nodes, graphRef.current.edges, ids);
    if (result.duplicatedIds.length === 0) return;
    commitGraph({ nodes: result.nodes, edges: result.edges }, 'content');
  }, [commitGraph]);

  // ——— Notes ———

  const addNote = useCallback(() => {
    if (graphRef.current.notes.length >= limits.notesMax) return;
    const note = buildNewNote(graphRef.current.nodes, t('notes.defaultTitle'));
    commitGraph({ notes: [...graphRef.current.notes, note] }, 'layout');
  }, [commitGraph, t]);

  const changeNote = useCallback((id: string, patch: Partial<CanvasNote>, coalesceKey?: string) => {
    const nextNotes = graphRef.current.notes.map(note => (note.id === id ? { ...note, ...patch } : note));
    commitGraph({ notes: nextNotes }, 'layout', coalesceKey);
  }, [commitGraph]);

  const deleteNote = useCallback((id: string) => {
    commitGraph({ notes: graphRef.current.notes.filter(note => note.id !== id) }, 'layout');
  }, [commitGraph]);

  // ——— Versions, Limits, Steps, Page Scaffold, Copilot ———

  const view = (next: number | null) => {
    setParams(current => {
      if (next === null) current.delete('version');
      else current.set('version', String(next));
      return current;
    }, { replace: true });
  };

  const restore = (def: Definition) => {
    const next = toFlow(def);
    commitGraph({ nodes: next.nodes, edges: next.edges, notes: def.notes ? def.notes.map(n => ({ ...n })) : [], runLimits: { max_concurrent: def.max_concurrent, dedupe_minutes: def.dedupe_minutes } }, 'content');
    setIssues([]);
    setFitTrigger(n => n + 1);
    toast({ title: t('versions.restored', { version: viewing }), tone: 'ok' });
    view(null);
  };

  const changeLimits = (next: RunLimits) => {
    commitGraph({ runLimits: next }, 'content', 'limits-edit');
    setIssues(current => current.filter(issue => issue.step !== '' || (issue.field !== 'max_concurrent' && issue.field !== 'dedupe_minutes') || next[issue.field] === runLimits[issue.field]));
  };

  const addStep = (type: StepType, at?: Position) => {
    const currentNodes = graphRef.current.nodes;
    const id = nextStepId(type, currentNodes.map(node => node.id));
    const anchor = at ? null : selected ?? currentNodes.find(node => node.id === TRIGGER) ?? null;
    let position: Position;
    if (at) position = at;
    else if (anchor) {
      position = { x: anchor.position.x + GAP_X, y: anchor.position.y };
      while (currentNodes.some(node => Math.abs(node.position.x - position.x) < NODE_W && Math.abs(node.position.y - position.y) < GAP_Y * 0.6)) position = { ...position, y: position.y + GAP_Y };
    } else position = { x: 0, y: 0 };
    const node: StepNode = { id, type: 'step', position, data: { step: newStep(type, id, t(`type.${type}`), position) }, selected: true };
    const nextNodes = [...currentNodes.map(item => (item.selected ? { ...item, selected: false } : item)), node];
    let nextEdges = graphRef.current.edges;
    if (anchor && !at && currentNodes.length <= limits.steps) {
      const fromCondition = anchor.type === 'step' && anchor.data.step.type === 'condition';
      const branch = fromCondition ? (nextEdges.some(edge => edge.source === anchor.id && edge.data?.branch === 'true') ? 'false' : 'true') : undefined;
      nextEdges = [...nextEdges, toEdge({ from: anchor.id, to: id, branch })];
    }
    commitGraph({ nodes: nextNodes, edges: nextEdges }, 'content');
    setIssues(current => current.filter(issue => issue.code !== 'no_steps'));
  };

  const onDrop = (event: DragEvent<HTMLDivElement>) => {
    const type = event.dataTransfer.getData(dragType) as StepType;
    if (!stepTypes.includes(type)) return;
    event.preventDefault();
    const point = flow.screenToFlowPosition({ x: event.clientX, y: event.clientY });
    addStep(type, { x: Math.round(point.x - NODE_W / 2), y: Math.round(point.y - 28) });
  };

  const changeNode = (id: string, next: Step | Trigger, before: Step | Trigger) => {
    const nextNodes = graphRef.current.nodes.map(node => {
      if (node.id !== id) return node;
      return node.type === 'trigger' ? { ...node, data: { trigger: next as Trigger } } : { ...node, data: { step: next as Step } };
    });
    commitGraph({ nodes: nextNodes }, 'content', `edit-${id}`);
    const stepKey = id === TRIGGER ? '' : id;
    setIssues(current => current.filter(issue => issue.step !== stepKey || !issue.field || valueAt(before, issue.field) === valueAt(next, issue.field)));
  };

  const deleteNode = (id: string) => { explicitDelete.current = true; void flow.deleteElements({ nodes: [{ id }] }); };

  const handleScaffoldPage = useCallback((pageStep: StepOf<'page'>, tpl: PageTemplate) => {
    const result = scaffoldPageQueries(
      pageStep,
      graphRef.current.nodes,
      graphRef.current.edges,
      tpl,
      catalog.data,
      slot => resolveLabel(slot.label_key, slot.label ?? slot.key),
    );
    if (result.boundCount === 0) {
      toast({ title: t('page.scaffoldNone'), tone: 'neutral' });
      return;
    }
    const laidOut = autoLayoutGraph(result.nodes, result.edges);
    commitGraph({ nodes: laidOut, edges: result.edges }, 'content');
    setIssues(current => current.filter(issue => issue.step !== pageStep.id || !issue.field?.startsWith('bindings.')));
    setFitTrigger(n => n + 1);
    toast({ title: t('page.scaffoldDone', { created: result.createdCount, bound: result.boundCount }), tone: 'ok' });
  }, [catalog.data, commitGraph, resolveLabel, t]);

  const handleApplyCopilot = useCallback((draft: CopilotResponse) => {
    const next = toFlow(draft.definition);
    const laidOut = autoLayoutGraph(next.nodes, next.edges);
    commitGraph(
      {
        nodes: laidOut,
        edges: next.edges,
        notes: draft.definition.notes ? draft.definition.notes.map(n => ({ ...n })) : [],
        runLimits: { max_concurrent: draft.definition.max_concurrent, dedupe_minutes: draft.definition.dedupe_minutes },
      },
      'content',
    );
    if (draft.name?.trim() && (!saved || name === t('editor.newName') || !name.trim())) {
      setName(draft.name.trim());
      mark('name');
    }
    if (draft.description?.trim() && !description.trim()) {
      setDescription(draft.description.trim());
    }
    setIssues(draft.issues ?? []);
    setFitTrigger(n => n + 1);
    toast({ title: t('copilot.appliedToast'), tone: 'ok' });
  }, [commitGraph, description, mark, name, saved, t]);

  const handleCacheTestResult = useCallback((stepId: string, response: TestStepResponse) => {
    const result = {
      status: response.status,
      output: response.output,
      error: response.reason_code || undefined,
      schema_paths: response.schema_paths ?? [],
      duration_ms: response.duration_ms,
    };
    setTested(current => ({
      draft: definition,
      results: {
        ...retainedStepTests(current?.results ?? {}, current?.draft ?? definition, definition, stepId),
        [stepId]: result,
      },
    }));
  }, [definition]);

  // ——— Saving and running ———

  const savedDefinition = useMemo(() => (workflow?.definition ? normalized(workflow.definition) : undefined), [workflow?.definition]);

  const send = (input: WorkflowInput, reviewed?: Workflow) => {
    if (!canSave || viewing !== null || create.isPending || update.isPending || (reviewed && !sameRevision(reviewed, workflow))) return;
    history.breakCoalesce();
    const submittedRevision = editRevision.current;
    const handlers = {
      onSuccess: (result: Workflow) => {
        if (submittedRevision === editRevision.current) {
          setEdits(clean);
          setIssues([]);
        }
        setBase({ version: result.version, updatedAt: result.updated_at });
        setReview(null);
        client.setQueryData<Workflow>(['workflows', 'one', result.id], { ...result, definition: result.definition ?? definition });
        const changed = !workflow || result.version !== workflow.version;
        const title = !changed ? t('editor.saved') : input.keep_enabled === false ? t('editor.savedDisabled', { version: result.version }) : t('editor.savedVersion', { version: result.version });
        toast({ title, tone: 'ok' });
        if (!saved) {
          leave.pass();
          void navigate(`/workflows/${result.id}`, { replace: true, state: { created: true } });
        }
      },
      onError: (error: Error) => {
        setReview(null);
        if (error instanceof ApiError && (error.code === 'workflows.confirm_enabled_required' || error.code === 'workflows.version_conflict')) {
          void query.refetch();
          toast({ title: t('editor.saveFailed'), description: error.message, tone: 'bad' });
          return;
        }
        if (error instanceof ApiError && error.code === 'workflows.invalid' && Array.isArray(error.details?.issues)) showIssues(error.details.issues as Issue[]);
        else if (error instanceof ApiError && (error.code === 'workflows.name_required' || error.code === 'workflows.name_too_long')) {
          setNameBad(count => count + 1);
          toast({ title: error.message, tone: 'bad' });
        } else toast({ title: t('editor.saveFailed'), description: error.message, tone: 'bad' });
      },
    };
    const against = reviewed ? { version: reviewed.version, updated_at: reviewed.updated_at } : { version: base.version, updated_at: base.updatedAt };
    if (saved) update.mutate({ ...input, ...against }, handlers);
    else create.mutate(input, handlers);
  };

  const save = (overwrite?: Workflow) => {
    if (!canSave || viewing !== null || create.isPending || update.isPending) return;
    const trimmed = name.trim();
    if (!trimmed || [...trimmed].length > limits.name) {
      setNameBad(count => count + 1);
      nameField.current?.focus();
      return;
    }
    const local = localIssues(definition, catalog.data, reportTemplates.templatesMap);
    if (local.length) { showIssues(local); return; }
    if (overwrite && !sameRevision(overwrite, workflow)) return;
    if (newer && workflow && !overwrite) { setReview({ kind: 'overwrite', workflow }); return; }
    if (workflow?.enabled && (!savedDefinition || contentOf(definition) !== contentOf(savedDefinition))) {
      setReview({ kind: 'enabled', workflow: overwrite ?? workflow });
      return;
    }
    send({ name: trimmed, description, definition }, overwrite);
  };

  useEditorShortcuts({
    panelRef: panel,
    canOperate,
    viewing,
    onSave: () => save(),
    onUndo: applyUndo,
    onRedo: applyRedo,
    onDuplicate: handleDuplicate,
    onToggleSearch: () => setSearchOpen(open => !open),
  });

  const savedTrigger = workflow?.definition?.trigger ?? workflow?.trigger;
  const runInputs = savedTrigger?.type === 'manual' ? savedTrigger.inputs ?? [] : [];
  const readsIncident = savedTrigger?.type === 'incident' || JSON.stringify(workflow?.definition?.steps ?? []).includes('trigger.incident.');
  const versionChanged = !!workflow && workflow.version !== base.version;
  const canRun = canOperate && saved && ready && viewing === null && !versionChanged && !startRun.isPending;
  const start = (input: ManualRunInput) => {
    if (!canRun || input.version !== workflow?.version) return;
    const confirmedRevision = editRevision.current;
    startRun.mutate(input, {
      onSuccess: run => {
        setRunDialog(current => current && { ...current, open: false });
        if (confirmedRevision === editRevision.current) leave.pass();
        void navigate(`/workflows/${run.workflow_id || workflowID}/runs/${run.id}`);
      },
      onError: error => {
        if (error instanceof ApiError && error.code === 'workflows.version_conflict') {
          void query.refetch();
          if (!runDialog?.open) toast({ title: t('editor.runFailed'), description: error.message, tone: 'bad' });
          return;
        }
        const invalid = error instanceof ApiError && error.code === 'workflows.invalid' && Array.isArray(error.details?.issues);
        if (invalid) {
          setRunDialog(current => current && { ...current, open: false });
          view(null);
          showIssues(error.details!.issues as Issue[]);
        }
        if (invalid || !runDialog?.open) toast({ title: t('editor.runFailed'), description: error.message, tone: 'bad' });
      },
    });
  };
  const run = () => {
    if (!canRun || !workflow) return;
    startRun.reset();
    if (runInputs.length || readsIncident || dirty) {
      setRunDialog({ key: Date.now(), open: true, version: workflow.version, inputs: runInputs, incident: readsIncident });
    } else start({ version: workflow.version, inputs: {} });
  };

  const toggle = (next: boolean) => {
    if (!workflow || !ready || viewing !== null) return;
    if (next) { setEnabling(true); return; }
    setEnabled.mutate({ id: workflow.id, enabled: false, version: workflow.version }, {
      onSuccess: () => toast({ title: t('list.disabledToast', { name: workflow.name }), tone: 'ok' }),
      onError: error => toast({ title: t('list.toggleFailed'), description: error.message, tone: 'bad' }),
    });
  };

  return (
    <div className="flex h-full min-h-[560px] flex-col">
      <EditorHeader
        name={name}
        nameBad={nameBad}
        nameFieldRef={nameField}
        readOnly={readOnly}
        viewing={viewing}
        workflow={workflow}
        savedTrigger={savedTrigger}
        isAdmin={isAdmin}
        canOperate={canOperate}
        ready={ready}
        dirty={dirty}
        saved={saved}
        enabled={enabled}
        canSave={canSave}
        canRun={canRun}
        versionChanged={versionChanged}
        savingPending={create.isPending || update.isPending}
        savingForEnabledReview={review?.kind === 'enabled'}
        runPendingInline={startRun.isPending && !runDialog?.open}
        togglePending={setEnabled.isPending}
        onBack={() => void navigate('/workflows')}
        onNameChange={next => { setName(next); mark('name'); if (nameBad) setNameBad(0); }}
        onViewVersion={next => view(next === workflow?.version && !dirty ? null : next)}
        onToggleEnabled={toggle}
        onOpenRuns={() => setRunsOpen(true)}
        onSave={() => save()}
        onRun={run}
      />

      {workflow && unavailable && <RefreshWarning query={query} />}
      {catalog.isError && (
        <div role="alert" className="flex shrink-0 items-center gap-2 border-b border-bad-line bg-bad-soft px-5 py-1.5 text-[13px] text-bad-text">
          {t('editor.catalogFailed')}<span className="text-xs text-muted">{catalog.error.message}</span>
          <Button size="sm" className="ml-auto" onClick={() => void catalog.refetch()}>{t('retry')}</Button>
        </div>
      )}

      <div className="relative flex min-h-0 flex-1">
        {canOperate && viewing === null && <Palette onAdd={type => addStep(type)} />}
        <div className="relative min-w-0 flex-1 overflow-hidden">
          {viewing !== null && (
            version.data?.definition ? (
              <VersionView
                key={viewing} version={version.data} definition={version.data.definition} catalog={catalog.data}
                restorable={canOperate && !(viewing === workflow?.version && !dirty)}
                onClose={() => view(null)} onRestore={() => restore(version.data!.definition!)}
              />
            ) : (
              <div className="grid h-full place-items-center">
                {version.isError ? (
                  <EmptyState
                    tone="bad" title={t('versions.failed')}
                    action={<span className="flex gap-2"><Button size="sm" onClick={() => void version.refetch()}>{t('retry')}</Button><Button size="sm" onClick={() => view(null)}>{t('versions.back')}</Button></span>}
                  >
                    {version.error.message}
                  </EmptyState>
                ) : <Spinner size={18} />}
              </div>
            )
          )}
          {viewing === null && (
            <>
              <Canvas
                mode={readOnly ? 'view' : 'edit'}
                nodes={nodes}
                edges={edges}
                notes={notes}
                catalog={catalog.data}
                issues={issueCounts}
                focusId={selectedID}
                focusKey={focusKey}
                fitTrigger={fitTrigger}
                panelOpen={!!selected}
                onNodesChange={onNodesChange}
                onEdgesChange={onEdgesChange}
                onNodeDragStop={history.breakCoalesce}
                onConnect={onConnect}
                isValidConnection={isValidConnection}
                onDeleteEdge={deleteEdge}
                onInsertOnEdge={readOnly ? undefined : insertOnEdge}
                onQuickConnectStep={readOnly ? undefined : quickConnectStep}
                onChangeNote={readOnly ? undefined : changeNote}
                onCommitNote={history.breakCoalesce}
                onDeleteNote={readOnly ? undefined : deleteNote}
                onDrop={onDrop}
                onBeforeDelete={onBeforeDelete}
              >
                {canOperate && <AddStepMenu onAdd={type => addStep(type)} />}
                <CanvasToolbar
                  nodes={nodes}
                  canEdit={canOperate}
                  panelOpen={!!selected}
                  canUndo={history.canUndo}
                  canRedo={history.canRedo}
                  selectedStepCount={selectedStepsCount}
                  noteCount={notes.length}
                  maxNotes={limits.notesMax}
                  searchOpen={searchOpen}
                  onSearchOpenChange={setSearchOpen}
                  onUndo={applyUndo}
                  onRedo={applyRedo}
                  onAutoLayout={handleAutoLayout}
                  onDuplicate={handleDuplicate}
                  onAddNote={addNote}
                  onFocusNode={focusNode}
                  onOpenCopilot={() => setCopilotOpen(true)}
                />
                <IssuesBar issues={liveIssues} onFocus={focusIssue} />
              </Canvas>
              <aside
                ref={panel} tabIndex={-1} data-quiet-focus
                aria-label={t('editor.panel')} data-open={!!selected} inert={!selected}
                onKeyDown={event => {
                  if (event.key === 'Backspace' || event.key === 'Delete') event.stopPropagation();
                  if (event.key === 'Escape' && !event.defaultPrevented && event.currentTarget.contains(event.target as Node)) closePanel();
                }}
                className="wf-panel"
              >
                {shownNode && (
                  <RefsContext.Provider value={refGroups}>
                    <Inspector
                      node={shownNode} catalog={catalog.data} readOnly={readOnly}
                      steps={definition.steps} edges={definition.edges}
                      issues={issues.filter(issue => (shownNode.id === TRIGGER ? !issue.step && !!issue.field : issue.step === shownNode.id))}
                      limitsValue={runLimits}
                      cachedTest={shownNode.type === 'step' ? testCache[shownNode.id] : undefined}
                      onLimits={changeLimits}
                      onStep={step => changeNode(shownNode.id, step, shownNode.type === 'step' ? shownNode.data.step : step)}
                      onTrigger={next => changeNode(TRIGGER, next, shownNode.type === 'trigger' ? shownNode.data.trigger : next)}
                      onTestStep={step => setTestingStepId(step.id)}
                      onScaffoldPage={handleScaffoldPage}
                      onDelete={() => deleteNode(shownNode.id)}
                      onClose={closePanel}
                    />
                  </RefsContext.Provider>
                )}
              </aside>
            </>
          )}
        </div>
      </div>

      <EditorOverlays
        workflowID={workflowID}
        workflow={workflow}
        viewing={viewing}
        canOperate={canOperate}
        dirty={dirty}
        unavailable={unavailable}
        definition={definition}
        savedDefinition={savedDefinition}
        catalog={catalog.data}
        testingStep={testingStep}
        testCache={testCache}
        copilotOpen={copilotOpen}
        runsOpen={runsOpen}
        runDialog={runDialog}
        enabling={enabling}
        review={review}
        leave={leave}
        startRunPending={startRun.isPending}
        startRunError={startRun.error}
        updatePending={update.isPending}
        onCacheTestResult={handleCacheTestResult}
        onCloseTestStep={() => setTestingStepId(null)}
        onApplyCopilot={handleApplyCopilot}
        onCloseCopilot={() => setCopilotOpen(false)}
        onCloseRuns={() => setRunsOpen(false)}
        onCloseRunDialog={() => setRunDialog(current => current && { ...current, open: false })}
        onStartRun={start}
        onCloseEnabling={() => setEnabling(false)}
        onCloseReview={() => setReview(null)}
        onChooseSaveEnabled={(keep, wf) => send({ name: name.trim(), description, definition, keep_enabled: keep }, wf)}
        onConfirmOverwrite={wf => { setReview(null); save(wf); }}
      />
    </div>
  );
}

/** `/workflows/new` and `/workflows/:id`: the graph editor. A new workflow keeps its editor when its first save gives it an id. */
export function EditorPage() {
  const { id = 'new' } = useParams();
  const location = useLocation();
  const navigate = useNavigate();
  const workflowID = id === 'new' ? null : Number(id) || null;
  const workflow = useWorkflow(workflowID);
  const state = location.state as { created?: boolean; template?: Template; copilotDraft?: CopilotResponse } | null;
  const session = useRef({ id, key: 0 });
  if (session.current.id !== id) {
    const firstSave = session.current.id === 'new' && !!state?.created;
    session.current = { id, key: firstSave ? session.current.key : session.current.key + 1 };
  }

  if (workflowID !== null && workflow.isPending) {
    return (
      <div aria-hidden className="flex h-full flex-col">
        <div className="flex h-[53px] items-center gap-3 border-b border-panel-2 px-5"><span className="ui-skeleton h-5 w-56 rounded" /></div>
        <div className="flex min-h-0 flex-1"><div className="hidden w-[164px] border-r border-panel-2 bg-sidebar md:block" /><div className="grid flex-1 place-items-center"><Spinner size={18} /></div></div>
      </div>
    );
  }
  if (workflowID !== null && workflow.isError && !workflow.data) {
    const missing = workflow.error instanceof ApiError && workflow.error.status === 404;
    return <EditorLoadState missing={missing} errorMessage={workflow.error.message} onRetry={() => void workflow.refetch()} onBack={() => void navigate('/workflows')} />;
  }
  return (
    <ReactFlowProvider>
      <EditorBody
        key={session.current.key}
        query={workflow}
        workflowID={workflowID}
        template={workflowID === null ? state?.template ?? null : null}
        copilotDraft={workflowID === null ? state?.copilotDraft ?? null : null}
      />
    </ReactFlowProvider>
  );
}
