import { useEffect, useRef, type RefObject } from 'react';
import type { DocumentDetail } from './api';
import { TermHighlighted } from './common';
import { MarkdownView } from './MarkdownView';

/** Where to bring into view: a heading of a Markdown body (-1 = the top) or a block of a plain-text body. */
export interface BodyTarget {
  section: number;
  ordinal: number;
}

/**
 * The text of a document: Markdown and Word files render as Markdown, text and PDF files as their
 * blocks in order. Matches of `terms` are marked and `target` is scrolled into view, inside
 * `scroller` when given (a scrolling panel), otherwise in whatever scrolls the page.
 */
export function DocumentBody({ doc, terms = [], target, scroller }: { doc: DocumentDetail; terms?: string[]; target?: BodyTarget | null; scroller?: RefObject<HTMLElement | null> }) {
  const root = useRef<HTMLDivElement>(null);
  const markdown = doc.format === 'markdown' || doc.format === 'docx';

  useEffect(() => {
    if (!target || !root.current) return;
    const selector = markdown ? (target.section >= 0 ? `[data-section="${target.section}"]` : null) : target.ordinal >= 0 ? `[data-ordinal="${target.ordinal}"]` : null;
    const element = selector ? root.current.querySelector<HTMLElement>(selector) : null;
    const panel = scroller?.current;
    if (panel) {
      panel.scrollTop = element ? element.getBoundingClientRect().top - panel.getBoundingClientRect().top + panel.scrollTop - 8 : 0;
    } else if (element) {
      element.scrollIntoView({ block: 'start' });
    }
  }, [doc.id, doc.body, markdown, target?.section, target?.ordinal, scroller]);

  if (markdown) {
    // A body that opens with the title as its top heading repeats what the header above shows: it stays for screen readers and section links only.
    const first = doc.body.trimStart().split('\n', 1)[0].trim();
    const repeatsTitle = /^#\s/.test(first) && first.replace(/^#\s+/, '').trim() === doc.title.trim();
    return (
      <div ref={root} className={repeatsTitle ? '[&>div>h2:first-child]:sr-only' : undefined}>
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
