import { Suspense, useMemo } from 'react';
import { ErrorBoundary, lazyRetry as lazy } from '../../../app/ErrorBoundary';
import type { Step } from '../types';
import { A2uiFallback, A2uiPlaceholder } from './A2uiPlaceholder';
import { mediaAllowed, uiArgs } from './format';

// The renderer and its components load with the first interface.
const A2uiBlock = lazy(() => import('./A2uiBlock'));

/** A successful show_ui call: its card stands for it, the step leaves the list of calls. */
export const isShowUi = (step: Pick<Step, 'kind' | 'name' | 'status'>) => step.kind === 'tool' && step.name === 'show_ui' && step.status === 'ok';

/** The interfaces a reply showed, in the order it showed them. */
export function ShownUi({ steps }: { steps: Step[] | undefined }) {
  const shown = useMemo(
    () => (steps ?? []).flatMap(step => {
      const args = isShowUi(step) ? uiArgs(step.arguments) : null;
      return args ? [{ id: step.id, args }] : [];
    }),
    [steps],
  );
  if (shown.length === 0) return null;
  return (
    <div className="flex flex-col gap-3">
      {shown.map(({ id, args }) => (
        <ErrorBoundary key={id} fallback={retry => <A2uiFallback args={args} retry={retry} />}>
          <Suspense fallback={<A2uiPlaceholder />}>
            {mediaAllowed(args) ? <A2uiBlock args={args} /> : <A2uiFallback args={args} />}
          </Suspense>
        </ErrorBoundary>
      ))}
    </div>
  );
}
