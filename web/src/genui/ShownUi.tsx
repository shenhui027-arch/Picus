import { Suspense, useMemo } from 'react';
import { ErrorBoundary, lazyRetry as lazy } from '../app/ErrorBoundary';
import type { PanelComposer, Step } from './host';
import { A2uiFallback, A2uiPlaceholder } from './A2uiPlaceholder';
import { isObject, uiArgs, type UiPreview } from './format';

// The renderer and its components load with the first interface.
const A2uiBlock = lazy(() => import('./A2uiBlock'));

/** A successful show_ui call: its card stands for it, the step leaves the list of calls. */
export const isShowUi = (step: Pick<Step, 'kind' | 'name' | 'status'>) => step.kind === 'tool' && step.name === 'show_ui' && step.status === 'ok';

// Look at the slot name only after a call has ended. Failed arguments never enter the SDK.
export function replyUpdates(steps: Step[]) {
  const shown = steps.filter(isShowUi);
  const last = new Map<string, Step>();
  for (const step of steps) {
    if (step.kind !== 'tool' || step.name !== 'show_ui' || !['ok', 'error', 'denied'].includes(step.status)) continue;
    const id = isObject(step.arguments) && step.arguments.panel_id;
    if (typeof id === 'string' && id.trim() && (last.get(id)?.seq ?? -1) < step.seq) last.set(id, step);
  }
  const failed = new Set([...last].filter(([, step]) => !isShowUi(step)).map(([id]) => id));
  return { shown, failed };
}

/** The interfaces a reply showed, in the order it showed them. */
export function ShownUi({ steps, live, preview, compose }: { steps: Step[] | undefined; live?: boolean; preview?: UiPreview; compose?: PanelComposer }) {
  const { shown, failed } = useMemo(() => replyUpdates(steps ?? []), [steps]);
  // Never feed unfinished arguments into the catalog. Keep validated siblings mounted
  // while a subsequent tool call builds its own panel or replaces an existing one.
  const shape = live && preview && 'pending' in preview ? preview.pending : undefined;
  const draft = live && preview?.components ? preview : undefined;
  const pending = live && !draft && steps?.some(step => step.kind === 'tool' && step.name === 'show_ui' && step.status === 'running');
  if (!shown.length && !draft && !shape) return <>{compose?.([])}{pending && <A2uiPlaceholder />}</>;
  return (
    <>
      <ErrorBoundary fallback={retry => <>{compose?.([])}{shown.length ? <A2uiFallback args={uiArgs(shown[0].arguments) ?? { components: [] }} retry={retry} /> : <A2uiPlaceholder />}</>}>
        <Suspense fallback={<>{compose?.([])}<A2uiPlaceholder shape={shape} /></>}>
          <A2uiBlock steps={shown} failed={failed} compose={compose} preview={draft} />
          {(shape || pending) && <A2uiPlaceholder shape={shape} />}
        </Suspense>
      </ErrorBoundary>
    </>
  );
}
