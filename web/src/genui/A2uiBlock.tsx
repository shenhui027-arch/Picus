import { A2uiSurface, MarkdownComponentContext, type ReactCatalogComponent } from '@a2ui/react';
import { MessageProcessor, type ActionPayload, type ProcessableMessagePayload, type SurfaceModel } from '@a2ui/web_core';
import { Suspense, useLayoutEffect, useMemo, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { ErrorBoundary, lazyRetry as lazy } from '../app/ErrorBoundary';
import { A2uiFallback, A2uiPlaceholder, MetricScopeWarning } from './A2uiPlaceholder';
import { assistantCatalog } from './catalog';
import type { PanelComposer, Step } from './host';
import { rendererSurface } from './surface';
import { SourceContext } from './source';
import { projectPanels, projectViews, revisedSelections, type Panel } from './panels';
import { EvidenceContext, FailureContext, RankingWarnings } from './evidence';
import { LinkedFigures } from './linked';
import { groupReadings, readPanel, type Reading } from './reading';
import { ReadingGroup } from './layout';
import { LayoutContext, PanelViewContext, useA2uiReply, type PanelViews } from './context';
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

type BlockProps = { steps: Step[]; failed?: Set<string>; compose?: PanelComposer; views: { current: PanelViews } };

const BasicBlock = lazy(async () => {
  const { fullCatalog } = await import('./basicCatalog');
  return { default: (props: BlockProps) => <Panels {...props} catalog={fullCatalog} /> };
});

export default function A2uiBlock({ steps, ...props }: Omit<BlockProps, 'views'>) {
  const { viewId, messageId = viewId } = useA2uiReply();
  // A mixed reply may load the basic catalog midway through streaming.
  const views = useMemo(() => ({ current: new Map<string, Map<string, unknown>>() }), [messageId]);
  const own = steps.every(step => {
    const args = uiArgs(step.arguments);
    return !args || componentNames(args).every(name => assistantCatalog.components.has(name));
  });
  return own
    ? <Panels key={messageId} steps={steps} views={views} {...props} catalog={assistantCatalog} />
    : <BasicBlock key={messageId} steps={steps} views={views} {...props} />;
}

function Panels({ steps, views, catalog, compose, failed }: BlockProps & { catalog: typeof assistantCatalog }) {
  const { t } = useTranslation('assistant');
  const { selections, messageId, onSelect } = useA2uiReply();
  const panels = useMemo(() => projectPanels(steps, catalog), [steps, catalog]);
  useLayoutEffect(() => {
    if (!messageId || !onSelect || !selections?.length) return;
    for (const { ref, next } of revisedSelections(steps, panels, selections, messageId)) onSelect(next, ref);
  }, [steps, panels, selections, messageId, onSelect]);
  const { next, byPanel } = useMemo(() => projectViews(panels, views.current), [panels, views]);
  useLayoutEffect(() => { views.current = next; }, [views, next]);
  const plan = useMemo(() => panels.map(readPanel), [panels]);
  const ids = panels.map(panel => panel.key);
  const kids = panels.map((panel, i) => (
    <ErrorBoundary key={panel.key} resetKey={String(panel.id)} fallback={retry => <A2uiFallback args={panel.args} retry={retry} />}>
      <Suspense fallback={<A2uiPlaceholder />}>
        {panel.invalid ? <A2uiFallback args={panel.args} /> :
          <Surface panel={panel} views={byPanel.get(panel.key)} catalog={catalog} readings={plan[i].readings} />}
      </Suspense>
    </ErrorBoundary>
  ));
  const groups = groupReadings(plan.map(p => p.whole));
  const slots = groups.map(g => {
    const slot = panels[g.main].args.panel_id;
    return {
      key: ids[g.main],
      refs: plan[g.main].refs,
      content: (
        <div key={ids[g.main]} data-panel-group="" className="flex min-w-0 flex-col gap-2">
          <ReadingGroup group={g} kids={kids} ids={ids} shared={!!plan[g.main].whole?.note} />
          {slot && failed?.has(slot) && <span role="status" className="text-xs text-warn">{t('a2ui.updateFailed')}</span>}
        </div>
      ),
    };
  });
  return (
    <LinkedFigures panels={panels}>
      {compose ? compose(slots) : <div className="flex min-w-0 flex-col gap-3">{slots.map(s => s.content)}</div>}
    </LinkedFigures>
  );
}

function Surface({ panel, views, catalog, readings }: { panel: Panel; readings: Map<string, Reading>; views?: PanelViews; catalog: typeof assistantCatalog }) {
  const { t } = useTranslation('assistant');
  const { args, id, evidence } = panel;
  const { onAction, historical } = useA2uiReply();
  const active = useRef<{ processor: MessageProcessor<ReactCatalogComponent>; send: typeof onAction } | null>(null);

  // The processor owns only this step. Discard async actions after an update or unmount.
  const json = JSON.stringify(args);
  const { processor, interactive, snapshots, warnings, modes, lanes, names, source } = useMemo(() => {
    const { render, names, originals, warnings, modes, lanes } = rendererSurface(args, evidence);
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
    const source = {
      stepId: id, originals, operations: args.presentation?.operations,
      bindings: args.presentation?.bindings, rankings: args.presentation?.service_rankings,
    };
    return { processor, interactive, snapshots, warnings, modes, lanes, names, source };
  }, [catalog, id, json]);

  const display = useMemo(() => views && new Map([...views].map(([id, state]) => [names.get(id) ?? id, state])), [views, names]);

  useLayoutEffect(() => {
    active.current = { processor, send: historical ? undefined : onAction };
    return () => { active.current = null; };
  }, [processor, onAction, historical]);

  return (
    <PanelViewContext.Provider value={display}>
      <FailureContext.Provider value={args.presentation?.failures}>
        <MarkdownComponentContext.Provider value={TextMarkdown}>
          <EvidenceContext.Provider value={snapshots}>
            <div className="picus-a2ui ui-reveal flex flex-col gap-3" data-idle={onAction || historical ? undefined : ''}>
              <MetricScopeWarning args={args} />
              <RankingWarnings.Provider value={warnings}>
                <LayoutContext.Provider value={{ modes, lanes, readings }}>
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
      </FailureContext.Provider>
    </PanelViewContext.Provider>
  );
}
