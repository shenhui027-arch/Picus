import type { MarkdownComponentProps } from '@a2ui/react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';

/** Markdown in an interface: inline formatting and short lists, in the reply's type, without pictures or links. */
export function TextMarkdown({ markdown }: Pick<MarkdownComponentProps, 'markdown'>) {
  return (
    <div className="picus-a2ui-md">
      <ReactMarkdown remarkPlugins={[remarkGfm]} skipHtml disallowedElements={['img', 'a']} unwrapDisallowed>
        {markdown}
      </ReactMarkdown>
    </div>
  );
}
