import { A2uiSurface, MarkdownComponentContext, type ReactCatalogComponent } from '@a2ui/react';
import { MessageProcessor, type ActionPayload, type ProcessableMessagePayload, type SurfaceModel } from '@a2ui/web_core';
import { Suspense, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ErrorBoundary, lazyRetry as lazy } from '../app/ErrorBoundary';
import { A2uiFallback, A2uiPlaceholder, MetricScopeWarning } from './A2uiPlaceholder';
import { assistantCatalog } from './catalog';
import type { PanelComposer, Step } from './host';
import { rendererSurface } from './surface';
import { SourceContext } from './source';
import { projectPanels, projectViews, revisedSelections, type Panel } from './panels';
import { EvidenceContext, FailureContext, RankingWarnings } from './evidence';
import { CrossHighlightProvider } from './crossHighlight';
import { LinkedFigures } from './linked';
import { groupReadings, readPanel, type Reading } from './reading';
import { ReadingGroup } from './layout';
import { FlowRow } from './FlowRow';
import { SequenceContext, useEntranceQueue } from './flowSequence';
import { A2uiReplyContext, LayoutContext, PanelViewContext, useA2uiReply, type PanelViews } from './context';
import { TextMarkdown } from './markdown';
import { actionMessage, componentNames, isObject, modalTriggers, surfaceMessages, uiArgs, type Json, type UiArgs } from './format';

/** Whether a surface contains any chat-submitting action that becomes inactive in historical replies. */
export function hasInteractiveActions(components: readonly Json[], triggers: ReadonlySet<string>): boolean {
  return components.some(c => {
    if (c.component === 'Button') return !triggers.has(String(c.id));
    if (c.component === 'ActionBar' && Array.isArray(c.items)) {
      return c.items.some(item => isObject(item) && isObject(item.action) && !item.intent);
    }
    return false;
  });
}

/** What a button says it does: its event's userMessage, else the text on it, else the event name. */
function actionLabel(surface: SurfaceModel<ReactCatalogComponent> | undefined, action: ActionPayload): string {
  if (typeof action.userMessage === 'string' && action.userMessage.trim() !== '') return action.userMessage.trim();
  const button = surface?.componentsModel.get(action.sourceComponentId);
  const child = button?.properties.child;
  const text = typeof child === 'string' ? surface?.componentsModel.get(child)?.properties.text : undefined;
  return typeof text === 'string' && text.trim() !== '' ? text.trim() : action.name;
}

type BlockProps = { steps: Step[]; failed?: Set<string>; compose?: PanelComposer; views: { current: PanelViews }; preview?: UiArgs };

const BasicBlock = lazy(async () => {
  const { fullCatalog } = await import('./basicCatalog');
  return { default: (props: BlockProps) => <Panels {...props} catalog={fullCatalog} /> };
});

export default function A2uiBlock({ steps, ...props }: Omit<BlockProps, 'views'>) {
  const { viewId, messageId = viewId, streamed } = useA2uiReply();
  const views = useMemo(() => ({ current: new Map<string, Map<string, unknown>>() }), [messageId]);
  // Even a fully checked first call can be followed by a mixed panel. Keep
  // the same renderer from the first live frame through the stored reply.
  const own = !streamed && !props.preview && steps.every(step => {
    const args = uiArgs(step.arguments);
    return !args || componentNames(args).every(name => assistantCatalog.components.has(name));
  });
  return own
    ? <Panels key={messageId} steps={steps} views={views} {...props} catalog={assistantCatalog} />
    : <BasicBlock key={messageId} steps={steps} views={views} {...props} />;
}

function Panels({ steps, views, catalog, compose, failed, preview }: BlockProps & { catalog: typeof assistantCatalog }) {
  const { t } = useTranslation('assistant');
  const reply = useA2uiReply();
  const sequence = useEntranceQueue(reply.streamed);
  const { selections, messageId, onSelect } = reply;
  const panels = useMemo(() => projectPanels(steps, catalog), [steps, catalog]);
  useLayoutEffect(() => {
    if (!messageId || !onSelect || !selections?.length) return;
    for (const { ref, next } of revisedSelections(steps, panels, selections, messageId)) onSelect(next, ref);
  }, [steps, panels, selections, messageId, onSelect]);
  const { next, byPanel } = useMemo(() => projectViews(panels, views.current), [panels, views]);
  useLayoutEffect(() => { views.current = next; }, [views, next]);
  // An uncommitted projection isn't a step. Don't include it in evidence,
  // selection reconciliation, saved views, citation placement or deduplication.
  const pending = useMemo(() => {
    if (!preview) return;
    const panel = projectPanels([{ id: 0, seq: 0, arguments: preview }], catalog)[0];
    return panel && !panel.invalid && !panel.partial ? panel : undefined;
  }, [preview, catalog]);
  const visible = pending ? [...panels, pending] : panels;
  const plan = useMemo(() => panels.map(readPanel), [panels]);
  const ids = visible.map(panel => panel.key);
  const kids = visible.map((panel, i) => (
    <ErrorBoundary key={i} resetKey={String(panel.id)} fallback={retry => panel === pending ? <A2uiPlaceholder /> : <A2uiFallback args={panel.args} retry={retry} />}>
      <Suspense fallback={<A2uiPlaceholder />}>
        <A2uiReplyContext.Provider value={panel === pending ? { timezone: reply.timezone } : reply}>
          {panel.invalid ? <A2uiFallback args={panel.args} /> :
            <Surface panel={panel} drawing={panel === pending} views={byPanel.get(panel.key)} catalog={catalog} readings={(plan[i] ?? readPanel(panel)).readings} />}
        </A2uiReplyContext.Provider>
      </Suspense>
    </ErrorBoundary>
  ));
  const groups = groupReadings(plan.map(p => p.whole));
  if (pending) groups.push({ main: panels.length, more: [] });
  const slots = groups.map(g => {
    const slot = visible[g.main].args.panel_id;
    const drawing = visible[g.main] === pending;
    return {
      key: ids[g.main],
      refs: plan[g.main]?.refs ?? [],
      content: (
        <div key={g.main} data-panel-group="" data-ui-stream={sequence ? '' : undefined}
          data-ui-instant={reply.streamed && !sequence ? '' : undefined}
          data-ui-preview={drawing ? '' : undefined} className="flex min-w-0 flex-col gap-2">
          <FlowRow inline kids={[<ReadingGroup key="panel" group={g} kids={kids} ids={ids} shared={!!plan[g.main]?.whole?.note} />]} />
          {drawing && (
            <span role="status" className="inline-flex items-center gap-1.5 text-xs text-dim">
              <span aria-hidden className="home-pulse inline-block h-1.5 w-1.5 shrink-0 rounded-full bg-accent-fg" />
              {t('a2ui.preview')}
            </span>
          )}
          {slot && failed?.has(slot) && <span role="status" className="text-xs text-warn">{t('a2ui.updateFailed')}</span>}
        </div>
      ),
    };
  });
  return (
    <CrossHighlightProvider>
      <LinkedFigures panels={panels}>
        <SequenceContext.Provider value={sequence}>
          {compose ? compose(slots) : <div className="flex min-w-0 flex-col gap-3">{slots.map(s => s.content)}</div>}
        </SequenceContext.Provider>
        {preview && !pending && <A2uiPlaceholder />}
      </LinkedFigures>
    </CrossHighlightProvider>
  );
}

function Surface({ panel, views, catalog, readings, drawing }: {
  panel: Panel; readings: Map<string, Reading>; views?: PanelViews; catalog: typeof assistantCatalog; drawing: boolean;
}) {
  const { t } = useTranslation('assistant');
  const { args, id, evidence } = panel;
  const { onAction, historical } = useA2uiReply();
  const active = useRef<{ processor: MessageProcessor<ReactCatalogComponent>; send: (action: ActionPayload) => void } | null>(null);

  const json = JSON.stringify(args);
  const next = useMemo(() => {
    const { render, names, originals, warnings, modes, lanes } = rendererSurface(args, evidence);
    const snapshots = new Map([...evidence].map(([key, value]) => [names.get(key) ?? key, value]));
    const triggers = modalTriggers(render);
    const interactive = hasInteractiveActions(render.components, triggers);
    const source = {
      stepId: id, originals, operations: args.presentation?.operations,
      bindings: args.presentation?.bindings, rankings: args.presentation?.service_rankings,
    };
    return { render, catalog, drawing, triggers, interactive, snapshots, warnings, modes, lanes, names, source, readings };
  }, [catalog, id, json, drawing]);

  function start() {
    const processor: MessageProcessor<ReactCatalogComponent> = new MessageProcessor([catalog], action => {
      if (active.current?.processor === processor) active.current.send(action);
    });
    processor.processMessages(surfaceMessages(next.render) as unknown as ProcessableMessagePayload);
    return { processor, frame: next };
  }
  const [{ processor, frame }, setSurface] = useState(start);
  // Apply updates after render, before paint. The SDK and React must see the
  // same layout. Only a draft may grow into its first checked step. A later
  // revision always gets a fresh processor and cannot replay a stale action.
  useLayoutEffect(() => {
    if (frame === next) return;
    if (!frame.drawing || frame.catalog !== catalog) {
      setSurface(start());
      return;
    }
    const updates = surfaceMessages(next.render, frame.render);
    if (updates.length) processor.processMessages(updates as unknown as ProcessableMessagePayload);
    setSurface({ processor, frame: next });
  }, [next, frame, catalog, processor]);
  const { interactive, snapshots, warnings, modes, lanes, names, source } = frame;

  const display = useMemo(() => views && new Map([...views].map(([id, state]) => [names.get(id) ?? id, state])), [views, names]);

  useLayoutEffect(() => {
    if (frame !== next || drawing || historical || !onAction) return;
    active.current = { processor, send(action) {
      if (frame.triggers.has(action.sourceComponentId)) return;
      const surface = processor.model.surfacesMap.get(action.surfaceId);
      if (!surface?.componentsModel.get(action.sourceComponentId)) return;
      onAction(actionMessage({
        name: action.name, label: actionLabel(surface, action), context: action.context,
        source: {
          step_id: id, component_id: source.originals.get(action.sourceComponentId) ?? action.sourceComponentId, panel_id: args.panel_id,
          evidence: [...evidence].map(([component_id, { start, end, source }]) => ({ component_id, start, end, source })),
        },
      }));
    } };
    return () => { active.current = null; };
  }, [processor, frame, next, drawing, onAction, historical]);

  return (
    <PanelViewContext.Provider value={display}>
      <FailureContext.Provider value={args.presentation?.failures}>
        <MarkdownComponentContext.Provider value={TextMarkdown}>
          <EvidenceContext.Provider value={snapshots}>
            <div className="picus-a2ui ui-reveal flex flex-col gap-3" inert={frame.drawing} data-idle={onAction || historical ? undefined : ''}>
              <MetricScopeWarning args={args} />
              <RankingWarnings.Provider value={warnings}>
                <LayoutContext.Provider value={{ modes, lanes, readings: frame.readings }}>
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
