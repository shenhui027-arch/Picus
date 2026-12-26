import { AlertCircle, ArrowLeft, ChevronLeft, ChevronRight, History, Plus } from 'lucide-react';
import { useEffect, useRef, useState, type ReactElement, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, ConfirmDialog, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, EmptyState, IconButton, Page, Panel, Spinner, StatusDot, Switch, Tooltip, useKept } from '../../ui';
import { cx } from '../../ui/cx';
import type { CanvasNote, Catalog, CopilotResponse, Definition, Issue, ManualRunInput, Step, StepType, Trigger, Workflow } from './api';
import { dragType } from './Canvas';
import { EnableDialog, SaveEnabledDialog } from './confirm';
import { CopilotDialog } from './CopilotDialog';
import type { CachedStepTest } from './fields';
import type { RunLimits } from './Inspector';
import { limits, NODE_W, stepTypes, toFlow, type WfNode } from './model';
import { TypeMark, useIssueText } from './parts';
import { RunDialog, RunsDrawer } from './runs';
import { TestStepDrawer } from './TestStepDrawer';
import { VersionMenu } from './versions';

/** The value at a field of a step ("args.query" inside its config, "name" on the step itself), to tell which issues an edit touched. */
export function valueAt(subject: Step | Trigger | undefined, field: string): string {
  if (!subject) return '';
  const path = field.split('.');
  let value: unknown = 'config' in subject && !(path[0] in subject) ? subject.config : subject;
  for (const key of path) value = value && typeof value === 'object' ? (value as Record<string, unknown>)[key] : undefined;
  return JSON.stringify(value ?? null);
}

/** The first control in the panel a person would type into or pick, else the panel itself. */
export function focusInside(panel: HTMLElement | null) {
  if (!panel) return;
  const control = panel.querySelector<HTMLElement>('input:not([disabled]):not([readonly]), textarea:not([disabled]), button[role="combobox"]:not([disabled]), button[aria-pressed]:not([disabled])');
  (control ?? panel).focus({ preventScroll: true });
}

export const nodeElement = (id: string) => document.querySelector<HTMLElement>(`.react-flow__node[data-id="${CSS.escape(id)}"]`);

export const draftOf = (def: Definition, name: string, description: string) => ({
  ...toFlow(def),
  notes: def.notes ? def.notes.map(n => ({ ...n })) : [],
  runLimits: { max_concurrent: def.max_concurrent, dedupe_minutes: def.dedupe_minutes } as RunLimits,
  name,
  description,
});

export function buildNewNote(nodes: WfNode[], defaultTitle: string): CanvasNote {
  const picked = nodes.filter(n => n.selected);
  let x = 60;
  let y = 60;
  let width = 260;
  let height = 140;
  if (picked.length > 0) {
    const minX = Math.min(...picked.map(n => n.position.x));
    const minY = Math.min(...picked.map(n => n.position.y));
    const maxX = Math.max(...picked.map(n => n.position.x + NODE_W));
    const maxY = Math.max(...picked.map(n => n.position.y + 84));
    x = Math.round((minX - 24) / 10) * 10;
    y = Math.round((minY - 44) / 10) * 10;
    width = Math.max(240, Math.round((maxX - minX + 48) / 10) * 10);
    height = Math.max(140, Math.round((maxY - minY + 68) / 10) * 10);
  } else if (nodes.length > 0) {
    const maxY = Math.max(...nodes.map(n => n.position.y));
    x = 40;
    y = Math.round((maxY + 120) / 10) * 10;
  }
  return { id: `note_${Date.now().toString(36)}`, title: defaultTitle, text: '', x, y, width, height, color: 'neutral' };
}

/** The step palette: drag a step onto the canvas, or click to add it after the selected card. */
export function Palette({ onAdd }: { onAdd: (type: StepType) => void }) {
  const { t } = useTranslation('workflows');
  return (
    <aside aria-label={t('editor.palette')} className="flex w-[164px] shrink-0 max-md:hidden flex-col gap-0.5 overflow-y-auto overscroll-contain border-r border-panel-2 bg-sidebar px-2.5 py-3">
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

/** On a narrow screen the palette folds into this menu at the top left of the canvas; a pick goes after the selected card. */
export function AddStepMenu({ onAdd }: { onAdd: (type: StepType) => void }) {
  const { t } = useTranslation('workflows');
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button size="sm" className="absolute left-4 top-3 z-10 shadow-float md:hidden"><Plus size={14} aria-hidden />{t('editor.addStep')}</Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start">
        {stepTypes.map(type => (
          <DropdownMenuItem key={type} onSelect={() => onAdd(type)}><TypeMark type={type} size="sm" />{t(`type.${type}`)}</DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** Problems that belong to no card (no steps, a loop), and a way to step through the cards that have some. */
export function IssuesBar({ issues, onFocus }: { issues: Issue[]; onFocus: (issue: Issue) => void }) {
  const { t } = useTranslation('workflows');
  const text = useIssueText();
  const [index, setIndex] = useState(0);
  const [counted, setCounted] = useState(issues);
  if (counted !== issues) { setCounted(issues); setIndex(0); }
  const kept = useKept(issues.length ? issues : null) ?? [];
  const graph = kept.filter(issue => !issue.step && !issue.field);
  const located = kept.filter(issue => issue.step || issue.field);
  const go = (delta: number) => {
    const next = (index + delta + located.length) % located.length;
    setIndex(next);
    onFocus(located[next]);
  };
  return (
    <div data-open={issues.length > 0} inert={issues.length === 0} className="wf-rise absolute bottom-4 left-1/2 z-10 flex max-w-[min(560px,calc(100%-8rem))] items-center gap-2 rounded-lg border border-bad-line bg-panel px-3 py-1.5 text-[13px] shadow-float">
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

const isTypingTarget = (target: EventTarget | null) =>
  target instanceof HTMLElement && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable);

/** Registers editor keyboard shortcuts: Ctrl/Cmd+S, Ctrl/Cmd+K, Ctrl/Cmd+Z, Ctrl/Cmd+Shift+Z, Ctrl+Y, Ctrl/Cmd+D. */
export function useEditorShortcuts(handlers: {
  panelRef: RefObject<HTMLElement | null>;
  canOperate: boolean;
  viewing: number | null;
  onSave: () => void;
  onUndo: () => void;
  onRedo: () => void;
  onDuplicate: () => void;
  onToggleSearch: () => void;
}) {
  const ref = useRef(handlers);
  ref.current = handlers;
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.altKey || !(event.ctrlKey || event.metaKey)) return;
      if (event.target instanceof Element && event.target.closest('[role="dialog"], [role="alertdialog"]')) return;
      const key = event.key.toLowerCase();
      const s = ref.current;
      if (key === 's') {
        event.preventDefault();
        const active = document.activeElement;
        if (active instanceof HTMLElement && s.panelRef.current?.contains(active)) {
          active.blur();
          active.focus({ preventScroll: true });
          requestAnimationFrame(() => ref.current.onSave());
        } else s.onSave();
        return;
      }
      if (key === 'k' && s.viewing === null) {
        event.preventDefault();
        s.onToggleSearch();
        return;
      }
      if (!s.canOperate || s.viewing !== null || isTypingTarget(event.target)) return;
      if (key === 'z') {
        event.preventDefault();
        if (event.shiftKey) s.onRedo();
        else s.onUndo();
      } else if (key === 'y' && !event.shiftKey) {
        event.preventDefault();
        s.onRedo();
      } else if (key === 'd') {
        event.preventDefault();
        s.onDuplicate();
      }
    };
    // The canvas owns Ctrl+K while editing. Let the global palette see it only if unhandled.
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
  }, []);
}

export function EditorHeader({
  name,
  nameBad,
  nameFieldRef,
  readOnly,
  viewing,
  workflow,
  savedTrigger,
  isAdmin,
  canOperate,
  ready,
  dirty,
  saved,
  enabled,
  canSave,
  canRun,
  versionChanged,
  savingPending,
  savingForEnabledReview,
  runPendingInline,
  togglePending,
  onBack,
  onNameChange,
  onViewVersion,
  onToggleEnabled,
  onOpenRuns,
  onSave,
  onRun,
}: {
  name: string;
  nameBad: number;
  nameFieldRef: RefObject<HTMLInputElement | null>;
  readOnly: boolean;
  viewing: number | null;
  workflow: Workflow | null;
  savedTrigger: Trigger | undefined;
  isAdmin: boolean;
  canOperate: boolean;
  ready: boolean;
  dirty: boolean;
  saved: boolean;
  enabled: boolean;
  canSave: boolean;
  canRun: boolean;
  versionChanged: boolean;
  savingPending: boolean;
  savingForEnabledReview: boolean;
  runPendingInline: boolean;
  togglePending: boolean;
  onBack: () => void;
  onNameChange: (next: string) => void;
  onViewVersion: (version: number) => void;
  onToggleEnabled: (enabled: boolean) => void;
  onOpenRuns: () => void;
  onSave: () => void;
  onRun: () => void;
}) {
  const { t } = useTranslation('workflows');
  const primarySave = dirty || !saved;
  const saveButton = (
    <Button variant={primarySave ? 'primary' : 'secondary'} disabled={!canSave || viewing !== null || savingPending} onClick={onSave}>
      {savingPending && !savingForEnabledReview && <Spinner />}{t('editor.save')}
    </Button>
  );
  const runButton = (
    <Button variant={primarySave ? 'secondary' : 'primary'} disabled={!canRun} onClick={onRun}>
      {runPendingInline && <Spinner />}{t('editor.run')}
    </Button>
  );
  const blocked = (control: ReactElement, reason: string | null) =>
    reason ? <Tooltip content={reason}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{control}</span></Tooltip> : control;
  const enableBlock = !enabled && dirty ? t('editor.saveBeforeEnable') : null;

  return (
    <header className="flex shrink-0 flex-wrap items-center gap-x-2.5 gap-y-2 border-b border-panel-2 px-5 py-2.5">
      <IconButton size="md" label={t('editor.back')} onClick={onBack}><ArrowLeft size={16} aria-hidden /></IconButton>
      <input
        ref={nameFieldRef} key={nameBad} aria-label={t('form.name')} value={name} readOnly={readOnly || viewing !== null} maxLength={limits.name}
        onChange={event => onNameChange(event.target.value)}
        placeholder={t('editor.namePlaceholder')} data-quiet-focus aria-invalid={nameBad > 0 || undefined}
        className={cx(
          'motion-fast h-8 min-w-24 max-w-[min(520px,40vw)] max-sm:max-w-[60vw] [field-sizing:content] rounded-md border border-transparent bg-transparent px-1.5 text-base font-semibold text-fg transition-colors placeholder:text-dim hover:border-line-strong focus-visible:border-accent-fg focus-visible:bg-bg aria-invalid:border-bad read-only:hover:border-transparent',
          nameBad > 0 && 'ui-shake',
        )}
      />
      {workflow && <VersionMenu workflowID={workflow.id} current={workflow.version} viewing={viewing} onView={onViewVersion} />}
      {viewing === null && workflow && savedTrigger && savedTrigger.type !== 'manual' && (
        isAdmin ? blocked(
          <label className="ml-1 inline-flex cursor-pointer items-center gap-2 text-[13px] text-muted">
            <Switch checked={enabled} disabled={!ready || togglePending || !!enableBlock} onCheckedChange={onToggleEnabled} />
            {t(enabled ? 'status.enabled' : 'status.disabled')}
          </label>,
          enableBlock,
        ) : <Badge tone={enabled ? 'ok' : 'neutral'}>{t(enabled ? 'status.enabled' : 'status.disabled')}</Badge>
      )}
      {dirty && canOperate && (
        <span className="ui-reveal inline-flex items-center gap-1.5 text-xs text-dim">
          <StatusDot tone="warn" size="xs" />{t('editor.unsaved')}
        </span>
      )}
      <span className="ml-auto flex flex-wrap items-center justify-end gap-2">
        <Button disabled={!saved} onClick={onOpenRuns}><History size={14} aria-hidden />{t('editor.runs')}</Button>
        {canOperate && viewing === null && blocked(saveButton, enabled && !isAdmin ? t('editor.enabledNeedsAdmin') : null)}
        {canOperate && viewing === null && blocked(runButton, !saved ? t('editor.saveFirst') : versionChanged ? t('run.draftChanged') : null)}
      </span>
    </header>
  );
}

export function EditorLoadState({ missing, errorMessage, onRetry, onBack }: { missing: boolean; errorMessage?: string; onRetry: () => void; onBack: () => void }) {
  const { t } = useTranslation('workflows');
  return (
    <Page>
      <Panel>
        <EmptyState
          tone={missing ? 'neutral' : 'bad'} title={missing ? t('editor.notFound') : t('editor.loadFailed')}
          action={
            missing ? (
              <Button size="sm" onClick={onBack}>{t('editor.back')}</Button>
            ) : (
              <div className="flex flex-wrap items-center justify-center gap-2">
                <Button size="sm" onClick={onRetry}>{t('retry')}</Button>
                <Button size="sm" variant="ghost" onClick={onBack}>{t('editor.back')}</Button>
              </div>
            )
          }
        >
          {missing ? undefined : errorMessage}
        </EmptyState>
      </Panel>
    </Page>
  );
}

export function EditorOverlays({
  workflowID,
  workflow,
  viewing,
  canOperate,
  dirty,
  unavailable,
  definition,
  savedDefinition,
  catalog,
  testingStep,
  testCache,
  copilotOpen,
  runsOpen,
  runDialog,
  enabling,
  review,
  leave,
  startRunPending,
  startRunError,
  updatePending,
  onCacheTestResult,
  onCloseTestStep,
  onApplyCopilot,
  onCloseCopilot,
  onCloseRuns,
  onCloseRunDialog,
  onStartRun,
  onCloseEnabling,
  onCloseReview,
  onChooseSaveEnabled,
  onConfirmOverwrite,
}: {
  workflowID: number | null;
  workflow: Workflow | null;
  viewing: number | null;
  canOperate: boolean;
  dirty: boolean;
  unavailable: boolean;
  definition: Definition;
  savedDefinition: Definition | undefined;
  catalog: Catalog | undefined;
  testingStep: Step | null;
  testCache: Record<string, CachedStepTest>;
  copilotOpen: boolean;
  runsOpen: boolean;
  runDialog: { key: number; open: boolean; version: number; inputs: string[]; incident: boolean } | null;
  enabling: boolean;
  review: { kind: 'enabled' | 'overwrite'; workflow: Workflow } | null;
  leave: { held: boolean; stay: () => void; leave: () => void };
  startRunPending: boolean;
  startRunError: unknown;
  updatePending: boolean;
  onCacheTestResult: (stepId: string, response: import('./api').TestStepResponse) => void;
  onCloseTestStep: () => void;
  onApplyCopilot: (draft: CopilotResponse) => void;
  onCloseCopilot: () => void;
  onCloseRuns: () => void;
  onCloseRunDialog: () => void;
  onStartRun: (input: ManualRunInput) => void;
  onCloseEnabling: () => void;
  onCloseReview: () => void;
  onChooseSaveEnabled: (keep: boolean, wf: Workflow) => void;
  onConfirmOverwrite: (wf: Workflow) => void;
}) {
  const { t } = useTranslation('workflows');
  return (
    <>
      <TestStepDrawer
        open={testingStep !== null}
        step={testingStep}
        definition={definition}
        testCache={testCache}
        onCacheResult={onCacheTestResult}
        onClose={onCloseTestStep}
      />
      <CopilotDialog
        open={copilotOpen}
        currentDefinition={definition}
        catalog={catalog}
        onApply={onApplyCopilot}
        onClose={onCloseCopilot}
      />
      <RunsDrawer workflowID={workflowID} open={runsOpen} onClose={onCloseRuns} />
      {runDialog && canOperate && viewing === null && (
        <RunDialog
          key={runDialog.key} open={runDialog.open} version={runDialog.version} inputs={runDialog.inputs} incident={runDialog.incident} dirty={dirty}
          changed={runDialog.version !== workflow?.version} unavailable={unavailable}
          pending={startRunPending} error={startRunError}
          onClose={onCloseRunDialog} onRun={onStartRun}
        />
      )}
      {workflow && viewing === null && <EnableDialog workflowID={workflow.id} open={enabling} onClose={onCloseEnabling} />}
      <SaveEnabledDialog
        open={review?.kind === 'enabled'} before={savedDefinition} after={definition} nextVersion={(review?.workflow.version ?? 0) + 1} catalog={catalog}
        pending={updatePending} onClose={onCloseReview}
        onChoose={keep => { if (review?.kind === 'enabled') onChooseSaveEnabled(keep, review.workflow); }}
      />
      <ConfirmDialog
        open={review?.kind === 'overwrite'} onOpenChange={open => { if (!open) onCloseReview(); }}
        title={t('editor.staleTitle', { version: review?.workflow.version ?? 0 })} confirm={t('editor.staleConfirm')}
        onConfirm={() => { if (review?.kind === 'overwrite') onConfirmOverwrite(review.workflow); }}
      >
        {t('editor.staleText', { version: review?.workflow.version ?? 0 })}
      </ConfirmDialog>
      <ConfirmDialog
        open={leave.held} onOpenChange={open => { if (!open) leave.stay(); }} title={t('editor.discardTitle')} confirm={t('editor.discard')}
        onConfirm={leave.leave}
      >
        {t('editor.discardText')}
      </ConfirmDialog>
    </>
  );
}
