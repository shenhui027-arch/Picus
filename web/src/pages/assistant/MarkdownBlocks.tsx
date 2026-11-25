import { AlertTriangle, Check, ChevronRight, Copy } from 'lucide-react';
import {
  Children,
  createContext,
  isValidElement,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type ReactElement,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { copyToClipboard } from '../../lib/clipboard';
import ReactMarkdown, { defaultUrlTransform, type Components, type Options } from 'react-markdown';
import { Link } from 'react-router';
import remarkGfm from 'remark-gfm';
import { Popover, PopoverContent, PopoverTrigger, Tooltip, toast } from '../../ui';
import { cx } from '../../ui/cx';
import { useToolDisplayName } from './toolDisplay';
import type { Step } from './types';
import { splitUnconfirmedSection } from './unconfirmed';

export interface AssistantStepsLookup {
  byRef: Map<string, Step>;
}

const emptyStepsLookup: AssistantStepsLookup = { byRef: new Map() };

export const AssistantStepsContext = createContext<AssistantStepsLookup>(emptyStepsLookup);

export function buildStepsLookup(steps: Step[] | undefined): AssistantStepsLookup {
  const byRef = new Map<string, Step>();
  for (const step of steps ?? []) {
    if (step.ref && !byRef.has(step.ref)) {
      byRef.set(step.ref, step);
    }
  }
  return { byRef };
}

interface HastNode {
  type: string;
  tagName?: string;
  value?: string;
  properties?: Record<string, unknown>;
  children?: HastNode[];
}

const CITE_GROUP_RE = /(?:\[(?:E\d+|m\d+:E\d+)(?:\s*,\s*(?:E\d+|m\d+:E\d+))*\])+/g;
const SINGLE_REF_RE = /m\d+:E\d+|E\d+/g;

/**
 * Converts inline `[E5]` and `[m42:E5]` citations in text nodes (excluding code/pre/links)
 * into `<sup data-cite-refs="...">` nodes rendered cleanly as compact interactive chips.
 */
function rehypeCitationChips() {
  return (tree: HastNode) => {
    const visitNode = (node: HastNode, ancestors: HastNode[]) => {
      if (node.type === 'element' && (node.tagName === 'pre' || node.tagName === 'code' || node.tagName === 'a')) {
        return;
      }
      if (!node.children || node.children.length === 0) return;
      for (let i = 0; i < node.children.length; i += 1) {
        const child = node.children[i];
        if (child.type === 'text' && child.value) {
          const text = child.value;
          CITE_GROUP_RE.lastIndex = 0;
          if (!CITE_GROUP_RE.test(text)) continue;
          CITE_GROUP_RE.lastIndex = 0;
          const out: HastNode[] = [];
          let last = 0;
          let m: RegExpExecArray | null;
          while ((m = CITE_GROUP_RE.exec(text)) !== null) {
            if (m.index > last) {
              out.push({ type: 'text', value: text.slice(last, m.index) });
            }
            const refs = m[0].match(SINGLE_REF_RE) ?? [];
            const uniq = [...new Set(refs)];
            if (uniq.length > 0) {
              out.push({
                type: 'element',
                tagName: 'sup',
                properties: { dataCiteRefs: uniq.join(',') },
                children: [],
              });
            }
            last = m.index + m[0].length;
          }
          if (last < text.length) {
            out.push({ type: 'text', value: text.slice(last) });
          }
          if (out.length > 0) {
            node.children.splice(i, 1, ...out);
            i += out.length - 1;
          }
        } else {
          visitNode(child, [...ancestors, node]);
        }
      }
    };
    visitNode(tree, []);
  };
}

function CitationChip({ refCode }: { refCode: string }) {
  const { byRef } = useContext(AssistantStepsContext);
  const { t } = useTranslation('assistant');
  const toolDisplay = useToolDisplayName();
  const bare = refCode.includes(':') ? refCode.split(':')[1] : refCode;
  const step = byRef.get(refCode) ?? byRef.get(bare);
  const stepLabel = step ? toolDisplay(step.name, step.kind === 'delegate') : '';
  const tip = step
    ? `${stepLabel}${step.summary ? ` · ${step.summary}` : ''}`
    : t('citations.sourceRef', { ref: refCode });

  return (
    <Tooltip content={tip}>
      <span
        tabIndex={0}
        className="mx-0.5 inline-flex items-center rounded border border-line bg-panel-2 px-1 py-0 font-mono text-[10px] leading-4 text-muted motion-fast transition-colors hover:border-accent-fg hover:text-fg focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent"
      >
        {refCode}
      </span>
    </Tooltip>
  );
}

function CitationChipsGroup({ refsCsv }: { refsCsv: string }) {
  const { byRef } = useContext(AssistantStepsContext);
  const { t } = useTranslation('assistant');
  const toolDisplay = useToolDisplayName();
  const refs = refsCsv.split(',').filter(Boolean);
  if (refs.length === 0) return null;
  const visible = refs.slice(0, 2);
  const extra = refs.slice(2);

  return (
    <sup className="ml-0.5 inline-flex items-baseline align-baseline">
      {visible.map(ref => (
        <CitationChip key={ref} refCode={ref} />
      ))}
      {extra.length > 0 && (
        <Popover>
          <PopoverTrigger
            type="button"
            aria-label={t('citations.moreAria', { count: extra.length })}
            className="mx-0.5 inline-flex cursor-pointer items-center rounded border border-line bg-panel px-1 font-mono text-[10px] leading-4 text-dim motion-fast transition-colors hover:border-accent-fg hover:text-fg"
          >
            +{extra.length}
          </PopoverTrigger>
          <PopoverContent className="w-72 p-2.5 text-xs">
            <p className="m-0 mb-1.5 font-medium text-fg">{t('citations.popoverTitle')}</p>
            <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
              {refs.map(ref => {
                const bare = ref.includes(':') ? ref.split(':')[1] : ref;
                const step = byRef.get(ref) ?? byRef.get(bare);
                const stepLabel = step ? toolDisplay(step.name, step.kind === 'delegate') : '';
                return (
                  <li key={ref} className="flex items-start gap-2 rounded bg-panel-2/60 px-2 py-1">
                    <span className="shrink-0 font-mono text-[11px] font-semibold text-accent-fg">{ref}</span>
                    <span className="min-w-0 flex-1 break-words text-muted">
                      {step ? `${stepLabel}${step.summary ? ` · ${step.summary}` : ''}` : t('citations.sourceRef', { ref })}
                    </span>
                  </li>
                );
              })}
            </ul>
          </PopoverContent>
        </Popover>
      )}
    </sup>
  );
}

function extractPlainText(node: ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractPlainText).join('');
  if (isValidElement(node)) {
    const props = node.props as { children?: ReactNode };
    return extractPlainText(props.children);
  }
  return '';
}

function isNumericCellText(raw: string): boolean {
  const s = raw.trim();
  if (!s) return false;
  return /^[+-]?\d[\d,]*(?:\.\d+)?(?:\s*(?:%|ms|s|m|h|B|KB|MB|GB|KiB|MiB|GiB|qps|rps|\/s))?$/i.test(s);
}

/** Converts compact 2-column short Markdown tables into a crisp responsive 2-col KV metric card grid. */
function tryExtractKvCards(children: ReactNode): { label: string; value: ReactNode }[] | null {
  const sections = Children.toArray(children).filter(isValidElement) as ReactElement<{ children?: ReactNode }>[];
  const thead = sections.find(el => el.type === 'thead');
  const tbody = sections.find(el => el.type === 'tbody');
  if (!thead || !tbody) return null;

  const headRows = Children.toArray(thead.props.children).filter(isValidElement) as ReactElement<{ children?: ReactNode }>[];
  if (headRows.length !== 1) return null;
  const headerCells = Children.toArray(headRows[0].props.children).filter(isValidElement);
  if (headerCells.length !== 2) return null;

  const bodyRows = Children.toArray(tbody.props.children).filter(isValidElement) as ReactElement<{ children?: ReactNode }>[];
  if (bodyRows.length < 2 || bodyRows.length > 10) return null;

  const pairs: { label: string; value: ReactNode }[] = [];
  for (const row of bodyRows) {
    const cells = Children.toArray(row.props.children).filter(isValidElement) as ReactElement<{ children?: ReactNode }>[];
    if (cells.length !== 2) return null;
    const keyText = extractPlainText(cells[0].props.children).trim();
    const valText = extractPlainText(cells[1].props.children).trim();
    if (!keyText || !valText || keyText.length > 32 || valText.length > 56) return null;
    pairs.push({ label: keyText, value: cells[1].props.children });
  }
  return pairs;
}

function CodePre({ children, ...props }: ComponentProps<'pre'>) {
  const { t } = useTranslation('assistant');
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timerRef.current), []);

  const copyCode = async () => {
    const text = extractPlainText(children);
    if (!text) return;
    if (!await copyToClipboard(text)) {
      toast({ title: t('common:copyFailed'), tone: 'bad' });
      return;
    }
    setCopied(true);
    window.clearTimeout(timerRef.current);
    timerRef.current = window.setTimeout(() => setCopied(false), 1800);
  };

  return (
    <div className="group/code relative">
      <pre
        {...props}
        className="m-0 overflow-x-auto rounded-lg border border-line bg-code-bg px-3 py-2.5 pr-10 font-mono text-xs font-normal leading-[18px] text-code-fg [&_code]:rounded-none [&_code]:bg-transparent [&_code]:p-0 [&_code]:text-xs"
      >
        {children}
      </pre>
      <button
        type="button"
        onClick={copyCode}
        aria-label={copied ? t('message.copied') : t('message.copyCode')}
        title={copied ? t('message.copied') : t('message.copyCode')}
        className="motion-fast absolute right-2 top-2 grid size-6 place-items-center rounded border border-line bg-panel/90 text-dim opacity-0 transition-opacity hover:border-line-strong hover:text-fg focus-visible:opacity-100 group-hover/code:opacity-100"
      >
        {copied ? <Check size={12} className="text-ok" aria-hidden /> : <Copy size={12} aria-hidden />}
      </button>
    </div>
  );
}

function AssistantMarkdownTable({ children }: { children?: ReactNode }) {
  const kvCards = tryExtractKvCards(children);
  if (kvCards) {
    return (
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
        {kvCards.map((item, idx) => (
          <div
            key={`${item.label}-${idx}`}
            className="flex items-baseline justify-between gap-3 rounded-xl border border-panel-2 bg-bg/50 px-3 py-2"
          >
            <span className="truncate text-xs text-muted">{item.label}</span>
            <span className="shrink-0 font-mono text-[13px] font-semibold tabular-nums text-fg">
              {item.value}
            </span>
          </div>
        ))}
      </div>
    );
  }

  return (
    <div className="overflow-x-auto rounded-xl border border-panel-2 bg-bg/45">
      <table className="w-full border-collapse text-[13px] leading-5 [&_thead]:bg-panel-2/60">
        {children}
      </table>
    </div>
  );
}

const isEmbeddedImage = (src: string) => /^data:image\/(?:png|jpeg|gif|webp)[;,]/i.test(src);

function isConsolePath(href: string): boolean {
  if (!href.startsWith('/') || href.startsWith('//') || /[\s\\\u0000-\u001f\u007f]/.test(href)) return false;
  try {
    return new URL(href, window.location.origin).origin === window.location.origin;
  } catch {
    return false;
  }
}

function ImagePlaceholder({ src, alt }: { src: unknown; alt?: string }) {
  const { t, ready } = useTranslation('knowledge', { useSuspense: false });
  const name = alt ? `${alt} (${String(src ?? '')})` : String(src ?? '');
  return <span className="break-all text-muted">{ready ? t('image', { name }) : name}</span>;
}

const urlTransform: Options['urlTransform'] = (url, key, node) =>
  key === 'src' && node.tagName === 'img' && isEmbeddedImage(url) ? url : defaultUrlTransform(url);

const remarkPlugins: Options['remarkPlugins'] = [remarkGfm];
const rehypePlugins: Options['rehypePlugins'] = [rehypeCitationChips];

const assistantComponents: Components = {
  h1: ({ node: _node, ...props }) => <h2 {...props} className="mt-1 scroll-mt-2 text-base font-semibold leading-6 text-fg" />,
  h2: ({ node: _node, ...props }) => <h3 {...props} className="mt-1 scroll-mt-2 text-[15px] font-semibold leading-6 text-fg" />,
  h3: ({ node: _node, ...props }) => <h4 {...props} className="scroll-mt-2 text-sm font-semibold leading-[22px] text-fg" />,
  h4: ({ node: _node, ...props }) => <h5 {...props} className="scroll-mt-2 text-sm font-semibold leading-[22px] text-fg" />,
  h5: ({ node: _node, ...props }) => <h6 {...props} className="scroll-mt-2 text-[13px] font-semibold leading-5 text-fg" />,
  h6: ({ node: _node, ...props }) => <h6 {...props} className="scroll-mt-2 text-[13px] font-semibold leading-5 text-muted" />,
  p: ({ node: _node, ...props }) => <p {...props} className="m-0" />,
  ol: ({ node: _node, ...props }) => <ol {...props} className="m-0 flex list-decimal flex-col gap-2 pl-5" />,
  ul: ({ node: _node, ...props }) => <ul {...props} className="m-0 flex list-disc flex-col gap-2 pl-5" />,
  li: ({ node: _node, ...props }) => <li {...props} className="[&>pre]:mt-1.5 [&>ol]:mt-2 [&>ul]:mt-2" />,
  pre: ({ node: _node, ...props }) => <CodePre {...props} />,
  code: ({ node: _node, ...props }) => <code {...props} className="rounded bg-panel-2 px-1 font-mono text-[0.9em]" />,
  table: ({ node: _node, children }) => <AssistantMarkdownTable>{children}</AssistantMarkdownTable>,
  tr: ({ node: _node, ...props }) => <tr {...props} className="border-t border-panel-2 first:border-t-0 hover:bg-panel-2/35" />,
  th: ({ node: _node, ...props }) => (
    <th {...props} className="whitespace-nowrap px-3 py-2 text-left text-xs font-medium text-dim" />
  ),
  td: ({ node: _node, children, ...props }) => {
    const numeric = isNumericCellText(extractPlainText(children));
    return (
      <td
        {...props}
        className={cx(
          'min-w-[4.5em] px-3 py-2 align-top',
          numeric && 'text-right font-mono tabular-nums',
        )}
      >
        {children}
      </td>
    );
  },
  blockquote: ({ node: _node, ...props }) => (
    <blockquote {...props} className="m-0 flex flex-col gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5 text-[13px] leading-5 text-warn" />
  ),
  a: ({ node: _node, href, ...props }) =>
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
  hr: ({ node: _node, ...props }) => <hr {...props} className="m-0 border-line" />,
  sup: ({ node: _node, ...props }) => {
    const citeRefs = (props as Record<string, unknown>)['data-cite-refs'];
    if (typeof citeRefs === 'string') {
      return <CitationChipsGroup refsCsv={citeRefs} />;
    }
    return <sup {...props} />;
  },
};

function MarkdownContent({ body }: { body: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-3 break-words text-[14.5px] leading-[24px]">
      <ReactMarkdown
        remarkPlugins={remarkPlugins}
        rehypePlugins={rehypePlugins}
        components={assistantComponents}
        urlTransform={urlTransform}
      >
        {body}
      </ReactMarkdown>
    </div>
  );
}

/**
 * Assistant message Markdown renderer:
 * - Tier 1: clean concise typography
 * - Tier 2: carded compact tables, 2-column KV metric grids, superscript `[E5]`/`[m42:E5]` citation pills
 * - Default-collapsed amber count bar for unconfirmed / gaps sections
 */
export function MarkdownBlocks({ body }: { body: string }) {
  const { t } = useTranslation('assistant');
  const [unconfirmedOpen, setUnconfirmedOpen] = useState(false);

  const { mainBody, unconfirmed } = useMemo(() => splitUnconfirmedSection(body), [body]);

  return (
    <div className="flex min-w-0 flex-col gap-3">
      {mainBody && <MarkdownContent body={mainBody} />}
      {unconfirmed && (
        <div className="rounded-xl border border-warn/30 bg-warn-soft/35">
          <button
            type="button"
            aria-expanded={unconfirmedOpen}
            onClick={() => setUnconfirmedOpen(v => !v)}
            className="flex w-full items-center gap-2 px-3 py-2 text-left text-xs font-medium text-warn motion-fast transition-colors hover:bg-warn-soft/60"
          >
            <AlertTriangle size={13} className="shrink-0" aria-hidden />
            <span className="min-w-0 flex-1 truncate">
              {t('unconfirmed.summary', { title: unconfirmed.title, count: unconfirmed.itemCount })}
            </span>
            <ChevronRight
              size={14}
              aria-hidden
              className={cx('motion-base shrink-0 transition-transform', unconfirmedOpen && 'rotate-90')}
            />
          </button>
          <div className="chat-fold" data-open={unconfirmedOpen} inert={!unconfirmedOpen}>
            <div>
              {unconfirmedOpen && (
                <div className="border-t border-warn/20 px-3 py-2.5 text-muted">
                  <MarkdownContent body={unconfirmed.body} />
                </div>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
