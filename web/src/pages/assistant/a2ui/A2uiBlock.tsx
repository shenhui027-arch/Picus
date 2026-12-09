import { A2uiSurface, MarkdownComponentContext, type MarkdownComponentProps, type ReactCatalogComponent } from '@a2ui/react';
import { MessageProcessor, type ActionPayload, type ProcessableMessagePayload, type SurfaceModel } from '@a2ui/web_core';
import { TriangleAlert } from 'lucide-react';
import { Component, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { A2uiPlaceholder } from './A2uiPlaceholder';
import { assistantCatalog } from './catalog';
import { useA2uiReply } from './context';
import { actionMessage, blockText, componentNames, mediaAllowed, modalTriggers, parseBlock } from './format';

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

function Fallback({ source }: { source: string }) {
  const { t } = useTranslation('assistant');
  const text = blockText(source);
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

/** One interface block of a reply, rendered with the official A2UI React renderer. */
export default function A2uiBlock({ source }: { source: string }) {
  const { live, onAction } = useA2uiReply();
  const onActionRef = useRef(onAction);
  onActionRef.current = onAction;

  const state = useMemo(() => {
    const messages = parseBlock(source);
    if (!messages) return null;
    // The processor skips a component it does not know; the reader gets the block's text instead.
    if (componentNames(messages).some(name => !assistantCatalog.components.has(name)) || !mediaAllowed(messages)) return 'failed' as const;
    const triggers = modalTriggers(messages);
    const processor: MessageProcessor<ReactCatalogComponent> = new MessageProcessor([assistantCatalog], action => {
      const send = onActionRef.current;
      // A button that opens a modal only opens it.
      if (!send || triggers.has(`${action.surfaceId}/${action.sourceComponentId}`)) return;
      const surface = processor.model.surfacesMap.get(action.surfaceId);
      send(actionMessage({ name: action.name, label: actionLabel(surface, action), context: action.context }));
    });
    try {
      processor.processMessages(messages as unknown as ProcessableMessagePayload);
    } catch {
      return 'failed' as const;
    }
    return processor;
  }, [source]);

  const [surfaces, setSurfaces] = useState<SurfaceModel<ReactCatalogComponent>[]>([]);
  useEffect(() => {
    if (!state || state === 'failed') return;
    const sync = () => setSurfaces([...state.model.surfacesMap.values()]);
    sync();
    const created = state.onSurfaceCreated(sync);
    const deleted = state.onSurfaceDeleted(sync);
    return () => {
      created.unsubscribe();
      deleted.unsubscribe();
    };
  }, [state]);

  if (state === null) {
    // Still arriving, or (once the reply is stored) a block that never completed.
    if (live) return <A2uiPlaceholder />;
    return source.trim() === '' ? null : <Fallback source={source} />;
  }
  if (state === 'failed') return <Fallback source={source} />;
  return (
    <BlockBoundary fallback={<Fallback source={source} />}>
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
