import { consoleViews } from '../../app/genui/views';
import { SurfaceHost, type AnswerPanel } from '../../genui/host';
import { isShowUi, ShownUi } from '../../genui/ShownUi';
import { MarkdownBlocks } from './MarkdownBlocks';
import type { Step } from './types';

/** Keep the original text for copying and export. A body without bindings retains its old order. */
export function ReplyContent({ body, steps, live }: { body: string; steps?: Step[]; live?: boolean }) {
  const text = body && <div data-message-body><MarkdownBlocks body={body} /></div>;
  if (!steps?.some(isShowUi) && !(live && steps?.some(s => s.name === 'show_ui' && s.status === 'running'))) return text;
  const compose = (panels: AnswerPanel[]) => {
    if (!body || !panels.some(panel => panel.refs.length)) return <>{text}{panels.map(p => p.content)}</>;
    return <div data-message-body><MarkdownBlocks body={body} panels={panels} /></div>;
  };
  return (
    <SurfaceHost.Provider value={consoleViews}>
      <ShownUi steps={steps} live={live} compose={compose} />
    </SurfaceHost.Provider>
  );
}
