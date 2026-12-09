import { A2uiSurface, MarkdownComponentContext, type MarkdownComponentProps, type ReactCatalogComponent } from '@a2ui/react';
import { MessageProcessor, type ActionPayload, type ProcessableMessagePayload, type SurfaceModel } from '@a2ui/web_core';
import { TriangleAlert } from 'lucide-react';
import { Component, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { assistantCatalog } from './catalog';
import { useA2uiReply } from './context';
import { actionMessage, componentNames, mediaAllowed, modalTriggers, surfaceMessages, uiText, type UiArgs } from './format';

/** `Text` Markdown: inline formatting and short lists, in the reply's type. */
function TextMarkdown({ markdown }: MarkdownComponentProps) {
  return (
    <div className="picus-a2ui-md">
      <ReactMarkdown remarkPlugins={[remarkGfm]} skipHtml disallowedElements={['img', 'a']} unwrapDisallowed>
        {markdown}
      </ReactMarkdown>
    </div>
  );
}

/** What a button says it does: its event's userMessage, else the text on it, else the event name. */
function actionLabel(surface: SurfaceModel<ReactCatalogComponent> | undefined, action: ActionPayload): string {
  if (typeof action.userMessage === 'string' && action.userMessage.trim() !== '') return action.userMessage.trim();
  const button = surface?.componentsModel.get(action.sourceComponentId);
  const child = button?.properties.child;
  const text = typeof child === 'string' ? surface?.componentsModel.get(child)?.properties.text : undefined;
  return typeof text === 'string' && text.trim() !== '' ? text.trim() : action.name;
}

class BlockBoundary extends Component<{ fallback: ReactNode; children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    return this.state.failed ? this.props.fallback : this.props.children;
  }
}

function Fallback({ args }: { args: UiArgs }) {
  const { t } = useTranslation('assistant');
  const text = uiText(args);
  return (
    <div className="flex flex-col gap-1.5 rounded-xl border border-panel-2 bg-bg/40 px-3 py-2 text-[13px] leading-5">
      <span className="flex items-center gap-1.5 text-xs text-dim">
        <TriangleAlert size={12} aria-hidden className="shrink-0 text-warn" />
        {t('a2ui.failed')}
      </span>
      {text && <span className="whitespace-pre-wrap break-words text-muted">{text}</span>}
    </div>
  );
}

/** One interface a reply showed (a show_ui call), rendered with the official A2UI React renderer. */
export default function A2uiBlock({ args }: { args: UiArgs }) {
  const { onAction } = useA2uiReply();
  const onActionRef = useRef(onAction);
  onActionRef.current = onAction;

  // Steps are copied as the reply streams: the interface is drawn again only when it changed.
  const json = JSON.stringify(args);
  const state = useMemo(() => {
    // The processor skips a component it does not know; the reader gets the interface's text instead.
    if (componentNames(args).some(name => !assistantCatalog.components.has(name)) || !mediaAllowed(args)) return 'failed' as const;
    const triggers = modalTriggers(args);
    const processor: MessageProcessor<ReactCatalogComponent> = new MessageProcessor([assistantCatalog], action => {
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
  }, [json]);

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

  if (state === 'failed') return <Fallback args={args} />;
  return (
    <BlockBoundary fallback={<Fallback args={args} />}>
      <MarkdownComponentContext.Provider value={TextMarkdown}>
        <div className="picus-a2ui ui-reveal flex flex-col gap-3" data-idle={onAction ? undefined : ''}>
          {surfaces.map(surface => (
            <A2uiSurface key={surface.id} surface={surface} />
          ))}
        </div>
      </MarkdownComponentContext.Provider>
    </BlockBoundary>
  );
}
