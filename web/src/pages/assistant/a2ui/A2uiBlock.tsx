import { A2uiSurface, MarkdownComponentContext, type ReactCatalogComponent } from '@a2ui/react';
import { MessageProcessor, type ActionPayload, type ProcessableMessagePayload, type SurfaceModel } from '@a2ui/web_core';
import { useEffect, useMemo, useRef, useState } from 'react';
import { lazyRetry as lazy } from '../../../app/ErrorBoundary';
import { A2uiFallback } from './A2uiPlaceholder';
import { assistantCatalog } from './catalog';
import { useA2uiReply } from './context';
import { TextMarkdown } from './markdown';
import { actionMessage, componentNames, modalTriggers, surfaceMessages, type UiArgs } from './format';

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
  return {
    // The processor skips unknown components. Keep the readable fallback for those replies.
    default: ({ args }: { args: UiArgs }) => componentNames(args).every(name => fullCatalog.components.has(name))
      ? <Surface args={args} catalog={fullCatalog} />
      : <A2uiFallback args={args} />,
  };
});

/** One interface a reply showed (a show_ui call), rendered with the official A2UI React renderer. */
export default function A2uiBlock({ args }: { args: UiArgs }) {
  const own = componentNames(args).every(name => assistantCatalog.components.has(name));
  return own ? <Surface args={args} catalog={assistantCatalog} /> : <BasicBlock args={args} />;
}

function Surface({ args, catalog }: { args: UiArgs; catalog: typeof assistantCatalog }) {
  const { onAction } = useA2uiReply();
  const onActionRef = useRef(onAction);
  onActionRef.current = onAction;

  // Steps are copied as the reply streams: the interface is drawn again only when it changed.
  const json = JSON.stringify(args);
  const state = useMemo(() => {
    const triggers = modalTriggers(args);
    const processor: MessageProcessor<ReactCatalogComponent> = new MessageProcessor([catalog], action => {
      const send = onActionRef.current;
      // A button that opens a modal only opens it.
      if (!send || triggers.has(action.sourceComponentId)) return;
      const surface = processor.model.surfacesMap.get(action.surfaceId);
      send(actionMessage({ name: action.name, label: actionLabel(surface, action), context: action.context }));
    });
    try {
      processor.processMessages(surfaceMessages(args) as unknown as ProcessableMessagePayload);
    } catch {
      return 'failed' as const;
    }
    return processor;
  }, [catalog, json]);

  const [surfaces, setSurfaces] = useState<SurfaceModel<ReactCatalogComponent>[]>([]);
  useEffect(() => {
    if (state === 'failed') return;
    const sync = () => setSurfaces([...state.model.surfacesMap.values()]);
    sync();
    const created = state.onSurfaceCreated(sync);
    const deleted = state.onSurfaceDeleted(sync);
    return () => {
      created.unsubscribe();
      deleted.unsubscribe();
    };
  }, [state]);

  if (state === 'failed') return <A2uiFallback args={args} />;
  return (
    <MarkdownComponentContext.Provider value={TextMarkdown}>
      <div className="picus-a2ui ui-reveal flex flex-col gap-3" data-idle={onAction ? undefined : ''}>
        {surfaces.map(surface => (
          <A2uiSurface key={surface.id} surface={surface} />
        ))}
      </div>
    </MarkdownComponentContext.Provider>
  );
}
