import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import ReactMarkdown, { defaultUrlTransform, type Components, type Options } from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { SKIP, visit } from 'unist-util-visit';
import { Mark } from './common';
import { splitByTerms } from './termRanges';

/** The few fields of a hast node the plugins below read and write. */
interface HastNode {
  type: string;
  tagName?: string;
  value?: string;
  properties?: Record<string, unknown>;
  children?: HastNode[];
}

/**
 * Numbers every heading (h1–h6, in document order, from 0) as `data-section`, the same count the
 * server stores in a chunk's `section`, so a search hit can be scrolled to.
 */
function rehypeSectionIds() {
  return (tree: HastNode) => {
    let next = 0;
    visit(tree, node => {
      if (node.type === 'element' && /^h[1-6]$/.test(node.tagName ?? '')) {
        node.properties = { ...node.properties, dataSection: String(next++) };
      }
    });
  };
}

/** Wraps every match of the search terms in the text, code blocks included, in a `<mark>`. */
function rehypeMarkTerms(options: { terms: string[] }) {
  return (tree: HastNode) => {
    visit(tree, (node: HastNode, index: number | undefined, parent: HastNode | undefined) => {
      if (node.type !== 'text' || !parent || index === undefined) return;
      const pieces = splitByTerms(node.value ?? '', options.terms);
      if (!pieces.some(piece => piece.hit)) return;
      const replacement: HastNode[] = pieces.map(piece =>
        piece.hit ? { type: 'element', tagName: 'mark', properties: {}, children: [{ type: 'text', value: piece.text }] } : { type: 'text', value: piece.text },
      );
      parent.children?.splice(index, 1, ...replacement);
      return [SKIP, index + replacement.length];
    });
  };
}

/** Shown instead of an image whose source is not an embedded data: image; it is a component so the label follows the language. */
function ImagePlaceholder({ src, alt }: { src: unknown; alt?: string }) {
  // Not suspended on (the assistant renders Markdown before this namespace may have loaded): the bare name stands in meanwhile.
  const { t, ready } = useTranslation('knowledge', { useSuspense: false });
  const name = alt ? `${alt} (${String(src ?? '')})` : String(src ?? '');
  return <span className="break-all text-muted">{ready ? t('image', { name }) : name}</span>;
}

/** An embedded bitmap image; an embedded SVG could carry script once opened on its own, so it is refused like any address. */
const isEmbeddedImage = (src: string) => /^data:image\/(?:png|jpeg|gif|webp)[;,]/i.test(src);

/**
 * A path inside the console: one leading slash, and nothing a browser strips or rewrites while
 * parsing (whitespace, control characters, backslashes) that could turn it into `//other.host`.
 */
function isConsolePath(href: string): boolean {
  if (!href.startsWith('/') || href.startsWith('//') || /[\s\\\u0000-\u001f\u007f]/.test(href)) return false;
  try {
    return new URL(href, window.location.origin).origin === window.location.origin;
  } catch {
    return false;
  }
}

const components: Components = {
  h1: ({ node, ...props }) => <h2 {...props} className="mt-1 scroll-mt-2 text-base font-semibold leading-6" />,
  h2: ({ node, ...props }) => <h3 {...props} className="mt-1 scroll-mt-2 text-[15px] font-semibold leading-6" />,
  h3: ({ node, ...props }) => <h4 {...props} className="scroll-mt-2 text-sm font-semibold leading-[22px]" />,
  h4: ({ node, ...props }) => <h5 {...props} className="scroll-mt-2 text-sm font-semibold leading-[22px]" />,
  h5: ({ node, ...props }) => <h6 {...props} className="scroll-mt-2 text-[13px] font-semibold leading-5" />,
  h6: ({ node, ...props }) => <h6 {...props} className="scroll-mt-2 text-[13px] font-semibold leading-5 text-muted" />,
  p: ({ node, ...props }) => <p {...props} className="m-0" />,
  ol: ({ node, ...props }) => <ol {...props} className="m-0 flex list-decimal flex-col gap-2 pl-5" />,
  ul: ({ node, ...props }) => <ul {...props} className="m-0 flex list-disc flex-col gap-2 pl-5" />,
  li: ({ node, ...props }) => <li {...props} className="[&>pre]:mt-1.5 [&>ol]:mt-2 [&>ul]:mt-2" />,
  pre: ({ node, ...props }) => (
    <pre {...props} className="m-0 overflow-x-auto rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs font-normal leading-[18px] text-code-fg [&_code]:rounded-none [&_code]:bg-transparent [&_code]:p-0 [&_code]:text-xs" />
  ),
  code: ({ node, ...props }) => <code {...props} className="rounded bg-panel-2 px-1 font-mono text-[0.9em]" />,
  table: ({ node, ...props }) => (
    <div className="overflow-x-auto">
      <table {...props} className="w-full border-collapse text-[13px] leading-5" />
    </div>
  ),
  th: ({ node, ...props }) => <th {...props} className="border border-line px-2.5 py-1.5 whitespace-nowrap text-left font-medium text-dim" />,
  td: ({ node, ...props }) => <td {...props} className="border border-line min-w-[4.5em] px-2.5 py-1.5 align-top" />,
  blockquote: ({ node, ...props }) => <blockquote {...props} className="m-0 flex flex-col gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5 text-[13px] leading-5 text-warn" />,
  // A link inside the console (a path such as /knowledge/documents/12?lines=10-48, which answers and reports cite) moves within the app; any other opens a new tab.
  a: ({ node, href, ...props }) =>
    href && isConsolePath(href) ? (
      <Link {...props} to={href} className="text-accent-fg hover:underline" />
    ) : (
      <a {...props} href={href} target="_blank" rel="noreferrer noopener" className="text-accent-fg hover:underline" />
    ),
  img: ({ src, alt }) =>
    typeof src === 'string' && isEmbeddedImage(src) ? (
      <img src={src} alt={alt} className="max-w-full" />
    ) : (
      <ImagePlaceholder src={src} alt={alt} />
    ),
  hr: ({ node, ...props }) => <hr {...props} className="m-0 border-line" />,
  mark: ({ node, ...props }) => <Mark {...props} />,
};

/** The default URL filter, except that embedded bitmap images pass; the `img` component refuses every other address. */
const urlTransform: Options['urlTransform'] = (url, key, node) => (key === 'src' && node.tagName === 'img' && isEmbeddedImage(url) ? url : defaultUrlTransform(url));

const remarkPlugins: Options['remarkPlugins'] = [remarkGfm];

/**
 * A document body rendered from Markdown. Raw HTML in the source is not rendered. Headings carry
 * `data-section` numbers, and matches of `terms` are marked.
 */
export function MarkdownView({ body, terms = [] }: { body: string; terms?: string[] }) {
  const termsKey = terms.join('\n');
  // Without terms nothing is marked, and the text is not walked for them (the assistant re-renders its growing answer every frame).
  const rehypePlugins = useMemo<Options['rehypePlugins']>(() => (termsKey === '' ? [rehypeSectionIds] : [rehypeSectionIds, [rehypeMarkTerms, { terms: termsKey.split('\n') }]]), [termsKey]);
  return (
    <div className="flex min-w-0 flex-col gap-3 break-words text-sm leading-[22px]">
      <ReactMarkdown remarkPlugins={remarkPlugins} rehypePlugins={rehypePlugins} components={components} urlTransform={urlTransform}>
        {body}
      </ReactMarkdown>
    </div>
  );
}
