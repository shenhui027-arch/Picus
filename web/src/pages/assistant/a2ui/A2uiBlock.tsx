import { A2uiSurface, MarkdownComponentContext, type ReactCatalogComponent } from '@a2ui/react';
import { MessageProcessor, type ActionPayload, type ProcessableMessagePayload, type SurfaceModel } from '@a2ui/web_core';
import { Suspense, useLayoutEffect, useMemo, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { ErrorBoundary, lazyRetry as lazy } from '../../../app/ErrorBoundary';
import { A2uiFallback, A2uiPlaceholder, MetricScopeWarning } from './A2uiPlaceholder';
import { assistantCatalog } from './catalog';
import type { Step } from '../types';
import { rendererSurface } from './surface';
import { SourceContext } from './source';
import { projectPanels, type Panel } from './panels';
import { EvidenceContext, RankingWarnings } from './evidence';
import { LayoutContext, useA2uiReply } from './context';
import { TextMarkdown } from './markdown';
import { actionMessage, componentNames, modalTriggers, surfaceMessages, uiArgs } from './format';

/** What a button says it does: its event's userMessage, else the text on it, else the event name. */
function actionLabel(surface: SurfaceModel<ReactCatalogComponent> | undefined, action: ActionPayload): string {
  if (typeof action.userMessage === 'string' && action.userMessage.trim() !== '') return action.userMessage.trim();
  const button = surface?.componentsModel.get(action.sourceComponentId);
  const child = button?.properties.child;
  const text = typeof child === 'string' ? surface?.componentsModel.get(child)?.properties.text : undefined;
  return typeof text === 'string' && text.trim() !== '' ? text.trim() : action.name;
}

const BasicBlock = lazy(async () => {
  const { fullCatalog } = await import('./basicCatalog');
  return { default: ({ steps }: { steps: Step[] }) => <Panels steps={steps} catalog={fullCatalog} /> };
});

export default function A2uiBlock({ steps }: { steps: Step[] }) {
  const own = steps.every(step => {
    const args = uiArgs(step.arguments);
    return !args || componentNames(args).every(name => assistantCatalog.components.has(name));
  });
  return own ? <Panels steps={steps} catalog={assistantCatalog} /> : <BasicBlock steps={steps} />;
}

function Panels({ steps, catalog }: { steps: Step[]; catalog: typeof assistantCatalog }) {
  const panels = useMemo(() => projectPanels(steps, catalog), [steps, catalog]);
  return (
    <div className="flex flex-col gap-3">
      {panels.map(panel => (
        <ErrorBoundary key={panel.id} fallback={retry => <A2uiFallback args={panel.args} retry={retry} />}>
          <Suspense fallback={<A2uiPlaceholder />}>
            {panel.invalid ? <A2uiFallback args={panel.args} /> : <Surface panel={panel} catalog={catalog} />}
          </Suspense>
        </ErrorBoundary>
      ))}
    </div>
  );
}

function Surface({ panel, catalog }: { panel: Panel; catalog: typeof assistantCatalog }) {
  const { t } = useTranslation('assistant');
  const { args, id, evidence } = panel;
  const { onAction, historical } = useA2uiReply();
  const active = useRef<{ processor: MessageProcessor<ReactCatalogComponent>; send: typeof onAction } | null>(null);

  // The processor owns only this step. Discard async actions after an update or unmount.
  const json = JSON.stringify(args);
  const { processor, interactive, snapshots, warnings, modes, source } = useMemo(() => {
    const { render, names, originals, warnings, modes } = rendererSurface(args);
    const snapshots = new Map([...evidence].map(([key, value]) => [names.get(key) ?? key, value]));
    const triggers = modalTriggers(render);
    const interactive = render.components.some(c => c.component === 'Button' && !triggers.has(String(c.id)));
    const processor: MessageProcessor<ReactCatalogComponent> = new MessageProcessor([catalog], action => {
      if (active.current?.processor !== processor || !active.current.send || triggers.has(action.sourceComponentId)) return;
      const surface = processor.model.surfacesMap.get(action.surfaceId);
      if (!surface?.componentsModel.get(action.sourceComponentId)) return;
      active.current.send(actionMessage({
        name: action.name, label: actionLabel(surface, action), context: action.context,
        source: {
          step_id: id, component_id: originals.get(action.sourceComponentId) ?? action.sourceComponentId, panel_id: args.panel_id,
          evidence: [...evidence].map(([component_id, { start, end, source }]) => ({ component_id, start, end, source })),
        },
      }));
    });
    processor.processMessages(surfaceMessages(render) as unknown as ProcessableMessagePayload);
    return { processor, interactive, snapshots, warnings, modes, source: { stepId: id, originals } };
  }, [catalog, id, json]);

  useLayoutEffect(() => {
    active.current = { processor, send: onAction };
    return () => { active.current = null; };
  }, [processor, onAction]);

  return (
    <MarkdownComponentContext.Provider value={TextMarkdown}>
      <EvidenceContext.Provider value={snapshots}>
        <div className="picus-a2ui ui-reveal flex flex-col gap-3" data-idle={onAction || historical ? undefined : ''}>
          <MetricScopeWarning args={args} />
          <RankingWarnings.Provider value={warnings}>
            <LayoutContext.Provider value={modes}>
              <SourceContext.Provider value={source}>
                {[...processor.model.surfacesMap.values()].map(surface => (
                  <A2uiSurface key={surface.id} surface={surface} />
                ))}
              </SourceContext.Provider>
            </LayoutContext.Provider>
          </RankingWarnings.Provider>
          {panel.partial && <span className="text-xs text-muted">{t('a2ui.failed')}</span>}
          {interactive && historical && <span className="text-xs text-muted">{t('a2ui.pastAction')}</span>}
        </div>
      </EvidenceContext.Provider>
    </MarkdownComponentContext.Provider>
  );
}
