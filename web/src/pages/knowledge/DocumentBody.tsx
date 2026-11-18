import { useEffect, useRef, type RefObject } from 'react';
import type { DocumentDetail } from './api';
import { CodeView, type LineRange } from './CodeView';
import { TermHighlighted } from './common';
import { MarkdownView } from './MarkdownView';

/** Where to bring into view: a heading of a Markdown body (-1 = the top), a block of a plain-text body, or lines of a repository file. */
export interface BodyTarget {
  section: number;
  ordinal: number;
  lines?: LineRange | null;
}

/**
 * The text of a document: Markdown and Word files render as Markdown, repository files as code
 * with line numbers, text and PDF files as their blocks in order. Matches of `terms` are marked
 * and `target` is scrolled into view, inside `scroller` when given (a scrolling panel), otherwise
 * in whatever scrolls the page. `onWord` gets the identifier clicked in a repository file.
 */
export function DocumentBody({ doc, terms = [], target, scroller, onWord }: { doc: DocumentDetail; terms?: string[]; target?: BodyTarget | null; scroller?: RefObject<HTMLElement | null>; onWord?: (word: string) => void }) {
  const root = useRef<HTMLDivElement>(null);
  const code = doc.type === 'code';
  const markdown = doc.format === 'markdown' || doc.format === 'docx';

  useEffect(() => {
    if (code || !target || !root.current) return;
    const selector = markdown ? (target.section >= 0 ? `[data-section="${target.section}"]` : null) : target.ordinal >= 0 ? `[data-ordinal="${target.ordinal}"]` : null;
    const element = selector ? root.current.querySelector<HTMLElement>(selector) : null;
    const panel = scroller?.current;
    if (panel) {
      panel.scrollTop = element ? element.getBoundingClientRect().top - panel.getBoundingClientRect().top + panel.scrollTop - 8 : 0;
    } else if (element) {
      element.scrollIntoView({ block: 'start' });
    }
  }, [doc.id, doc.body, code, markdown, target?.section, target?.ordinal, scroller]);

  if (code) return <CodeView body={doc.body} lines={target?.lines} terms={terms} scroller={scroller} onWord={onWord} />;
  if (markdown) {
    return (
      <div ref={root}>
        <MarkdownView body={doc.body} terms={terms} />
      </div>
    );
  }
  return (
    <div ref={root} className="flex flex-col gap-4">
      {doc.sections.map(section => (
        <div key={section.ordinal} data-ordinal={section.ordinal} className="flex scroll-mt-2 flex-col gap-1">
          {section.heading && (
            <h3 className="m-0 text-sm font-semibold">
              <TermHighlighted text={section.heading} terms={terms} />
            </h3>
          )}
          <p className="m-0 whitespace-pre-wrap break-words text-sm leading-[22px]">
            <TermHighlighted text={section.content} terms={terms} />
          </p>
        </div>
      ))}
    </div>
  );
}
