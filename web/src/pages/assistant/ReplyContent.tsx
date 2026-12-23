import { consoleViews } from '../../app/genui/views';
import { SurfaceHost, type AnswerPanel } from '../../genui/host';
import { isShowUi, ShownUi } from '../../genui/ShownUi';
import type { UiArgs } from '../../genui/format';
import { MarkdownBlocks } from './MarkdownBlocks';
import type { Step } from './types';

/** Keep the original text for copying and export. A body without bindings retains its old order. */
export function ReplyContent({ body, steps, live, preview }: { body: string; steps?: Step[]; live?: boolean; preview?: UiArgs }) {
  const text = body && <div data-message-body><MarkdownBlocks body={body} /></div>;
  if (!steps?.some(isShowUi) && !(live && (preview || steps?.some(s => s.name === 'show_ui' && s.status === 'running')))) return text;
  const compose = (panels: AnswerPanel[]) => {
    if (!body || !panels.some(panel => panel.refs.length)) return <>{text}{panels.map(p => p.content)}</>;
    return <div data-message-body><MarkdownBlocks body={body} panels={panels} /></div>;
  };
  return (
    <SurfaceHost.Provider value={consoleViews}>
      <ShownUi steps={steps} live={live} preview={preview} compose={compose} />
    </SurfaceHost.Provider>
  );
}
