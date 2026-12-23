import { AlertTriangle, ChevronRight } from 'lucide-react';
import {
  Children,
  createContext,
  isValidElement,
  useCallback,
  useContext,
  useMemo,
  useState,
  type ComponentProps,
  type ReactElement,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import ReactMarkdown, { defaultUrlTransform, type Components, type Options } from 'react-markdown';
import { Link } from 'react-router';
import remarkGfm from 'remark-gfm';
import type { AnswerPanel } from '../../genui/host';
import { CopyButton } from '../../ui';
import { cx } from '../../ui/cx';
import { CitationChipGroup } from '../evidence/CitationChip';
import type { EvidenceItem } from '../evidence/EvidenceDrawer';
import { fetchStep } from './api';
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

function hastPlainText(node: HastNode): string {
  if (node.type === 'text') return node.value ?? '';
  if (!node.children) return '';
  return node.children.map(hastPlainText).join('');
}

const SENTENCE_DELIM_RE = /[。！？\n]|(?<!\d)\.(?!\d)/g;

function extractSentenceAround(text: string, matchStart: number, matchEnd: number): string {
  let start = 0;
  SENTENCE_DELIM_RE.lastIndex = 0;
  let delim: RegExpExecArray | null;
  while ((delim = SENTENCE_DELIM_RE.exec(text)) !== null) {
    if (delim.index + delim[0].length <= matchStart) {
      start = delim.index + delim[0].length;
    } else {
      break;
    }
  }
  let end = text.length;
  SENTENCE_DELIM_RE.lastIndex = matchEnd;
  if ((delim = SENTENCE_DELIM_RE.exec(text)) !== null) {
    end = delim.index + delim[0].length;
  }
  return text.slice(start, end).replace(CITE_GROUP_RE, ' ').replace(/\s+/g, ' ').trim().slice(0, 300);
}

/** Honor GFM alignment first. Otherwise give a numeric column one edge, including its heading and missing values. */
function alignTableColumns(table: HastNode) {
  const rows = table.children?.flatMap(section => section.children?.filter(row => row.tagName === 'tr') ?? [])
    .map(row => row.children?.filter(cell => cell.tagName === 'th' || cell.tagName === 'td') ?? []);
  if (!rows || rows.length < 2) return;
  const [head, ...body] = rows;
  head.forEach((heading, column) => {
    if (heading.properties?.align) return;
    const values = body.map(row => row[column] ? hastPlainText(row[column]).trim() : '')
      .filter(value => value && !/^[—–-]$/.test(value));
    if (!values.length || !values.every(isNumericCellText)) return;
    for (const row of rows) {
      const cell = row[column];
      if (cell) cell.properties = { ...cell.properties, align: 'right' };
    }
  });
}

/** Turn inline citations into chips before measuring the surrounding table text. */
function rehypeAssistantContent() {
  return (tree: HastNode) => {
    const visitNode = (node: HastNode, ancestors: HastNode[]) => {
      if (node.type === 'element' && (node.tagName === 'pre' || node.tagName === 'code' || node.tagName === 'a')) {
        return;
      }
      if (!node.children || node.children.length === 0) return;
      let prefix = '';
      for (let i = 0; i < node.children.length; i += 1) {
        const child = node.children[i];
        if (child.type === 'text' && child.value) {
          const text = child.value;
          if (!text.includes('[')) {
            prefix = (prefix + text).slice(-300);
            continue;
          }
          const combined = prefix + text;
          const offset = prefix.length;
          const out: HastNode[] = [];
          let last = 0;
          // Extracting the sentence also uses CITE_GROUP_RE. Keep this iterator's cursor independent.
          for (const m of text.matchAll(CITE_GROUP_RE)) {
            if (m.index > last) {
              out.push({ type: 'text', value: text.slice(last, m.index) });
            }
            const refs = m[0].match(SINGLE_REF_RE) ?? [];
            const uniq = [...new Set(refs)];
            if (uniq.length > 0) {
              const citeText = extractSentenceAround(combined, offset + m.index, offset + m.index + m[0].length);
              out.push({
                type: 'element',
                tagName: 'sup',
                properties: {
                  dataCiteRefs: uniq.join(','),
                  ...(citeText ? { dataCiteText: citeText } : {}),
                },
                children: [],
              });
            }
            last = m.index + m[0].length;
          }
          if (last > 0 && last < text.length) {
            out.push({ type: 'text', value: text.slice(last) });
          }
          if (out.length > 0) {
            node.children.splice(i, 1, ...out);
            i += out.length - 1;
          }
          prefix = (prefix + text).slice(-300);
        } else {
          visitNode(child, [...ancestors, node]);
          prefix = (prefix + hastPlainText(child)).slice(-300);
        }
      }
      if (node.tagName === 'table') alignTableColumns(node);
    };
    visitNode(tree, []);
  };
}

function CitationChipsGroup({ refsCsv, citedText }: { refsCsv: string; citedText?: string }) {
  const { byRef } = useContext(AssistantStepsContext);
  const { t: tEvidence } = useTranslation('evidence', { useSuspense: false });
  const refs = useMemo(() => refsCsv.split(',').filter(Boolean), [refsCsv]);

  const resolve = useCallback(
    (refCode: string): EvidenceItem | null => {
      const bare = refCode.includes(':') ? refCode.split(':')[1] : refCode;
      const step = byRef.get(refCode) ?? byRef.get(bare);
      if (!step) return null;

      const inlineResult =
        step.concluded && step.full_result
          ? step.full_result
          : step.result || undefined;

      const needsFetch =
        step.id > 0 && (!inlineResult || (step.concluded === true && !step.full_result));

      const facts =
        (step.redacted ?? 0) > 0
          ? [
              {
                label: tEvidence('drawer.factLabels.redacted'),
                value: tEvidence('drawer.redacted', { count: step.redacted }),
              },
            ]
          : undefined;

      return {
        ref: refCode,
        tool: step.name,
        args: step.arguments,
        at: step.started_at,
        durationMs: step.duration_ms,
        status: step.status,
        summary: step.summary || step.error || '',
        result: inlineResult,
        loadFull: needsFetch
          ? async () => {
              const full = await fetchStep(step.id);
              if (full.concluded && full.full_result) return full.full_result;
              return full.result || full.error || '';
            }
          : undefined,
        facts,
        citedText,
      };
    },
    [byRef, citedText, tEvidence],
  );

  if (refs.length === 0) return null;
  return (
    <CitationChipGroup
      as="sup"
      refs={refs}
      resolve={resolve}
      maxVisible={2}
      className="ml-0.5 inline-flex items-baseline align-baseline"
    />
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
  // A trailing comparison such as “1.2 s（约 5 倍）” is still a measurement.
  const s = raw.replace(/[（(][^()（）]*[)）]$/, '').trim();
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
  const codeText = useMemo(() => extractPlainText(children), [children]);

  return (
    <div className="group/code relative">
      <pre
        {...props}
        className="m-0 overflow-x-auto rounded-lg border border-line bg-code-bg px-3 py-2.5 pr-10 font-mono text-xs font-normal leading-[18px] text-code-fg [&_code]:rounded-none [&_code]:bg-transparent [&_code]:p-0 [&_code]:text-xs"
      >
        {children}
      </pre>
      {codeText && (
        <CopyButton
          text={codeText}
          label={t('message.copyCode')}
          showText={false}
          size="xs"
          className="absolute right-2 top-2 border border-line bg-panel/90 opacity-0 focus-visible:opacity-100 group-hover/code:opacity-100"
        />
      )}
    </div>
  );
}

function AssistantMarkdownTable({ children }: { children?: ReactNode }) {
  const kvCards = tryExtractKvCards(children);
  if (kvCards) {
    return (
      <div className="@container">
        <div className="grid grid-cols-1 gap-2 @min-[30rem]:grid-cols-2">
          {kvCards.map((item, idx) => (
            <div
              key={`${item.label}-${idx}`}
              className="flex items-baseline justify-between gap-3 rounded-xl border border-panel-2 bg-bg/50 px-3 py-2 last:odd:col-span-full"
            >
              <span className="truncate text-xs text-muted">{item.label}</span>
              <span className="shrink-0 font-mono text-[13px] font-semibold tabular-nums text-fg">
                {item.value}
              </span>
            </div>
          ))}
        </div>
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
const rehypePlugins: Options['rehypePlugins'] = [rehypeAssistantContent];

// Only actual citation chips produced by the Markdown pass can anchor a panel.
// A reference inside a code sample, link, quote from another turn or raw HTML cannot.
function placePanels(panels: AnswerPanel[]) {
  return (tree: HastNode) => {
    const pending = new Set(panels.keys());
    const slot = (index: number): HastNode => ({ type: 'element', tagName: 'div', properties: { dataAnswerSlot: index }, children: [] });
    const result: HastNode[] = [];
    for (const block of tree.children ?? []) {
      result.push(block);
      if (block.type !== 'element' || !pending.size) continue;
      const refs = new Set<string>();
      function collect(node: HastNode) {
        const list = node.tagName === 'sup' && node.properties?.dataCiteRefs;
        if (typeof list === 'string') list.split(',').forEach(ref => refs.add(ref));
        node.children?.forEach(collect);
      }
      collect(block);
      for (const index of pending) {
        if (!panels[index].refs.some(ref => refs.has(ref))) continue;
        result.push(slot(index));
        pending.delete(index);
      }
    }
    for (const index of pending) result.push(slot(index));
    tree.children = [{ type: 'element', tagName: 'div', properties: { dataAnswerFlow: true }, children: result }];
  };
}

const AnswerSlots = createContext<AnswerPanel[]>([]);

// Resolve placeholders as keyed siblings of the prose. A citation can then
// move a panel without replacing its SVG, open table or running animation.
function AnswerFlow({ children }: { children: ReactNode }) {
  const slots = useContext(AnswerSlots);
  return Children.toArray(children).map(child => {
    const index = isValidElement<{ node?: HastNode }>(child) && child.props.node?.properties?.dataAnswerSlot;
    return typeof index === 'number' ? slots[index]?.content : child;
  });
}

const assistantComponents: Components = {
  div: ({ node, children }) => node?.properties?.dataAnswerFlow
    ? <AnswerFlow>{children}</AnswerFlow> : <div>{children}</div>,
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
  td: ({ node: _node, ...props }) => (
    <td {...props} className="min-w-[4.5em] px-3 py-2 align-top tabular-nums" />
  ),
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
    const record = props as Record<string, unknown>;
    const citeRefs = record['data-cite-refs'];
    const citeText = record['data-cite-text'];
    if (typeof citeRefs === 'string') {
      return <CitationChipsGroup refsCsv={citeRefs} citedText={typeof citeText === 'string' ? citeText : undefined} />;
    }
    return <sup {...props} />;
  },
};

function MarkdownContent({ body, panels }: { body: string; panels?: AnswerPanel[] }) {
  const plugins: Options['rehypePlugins'] = panels?.length
    ? [rehypeAssistantContent, () => placePanels(panels)] : rehypePlugins;
  return (
    <div className="flex min-w-0 flex-col gap-3 break-words text-[14.5px] leading-[24px]">
      <AnswerSlots.Provider value={panels ?? []}>
        <ReactMarkdown
          remarkPlugins={remarkPlugins}
          rehypePlugins={plugins}
          components={assistantComponents}
          urlTransform={urlTransform}
        >
          {body}
        </ReactMarkdown>
      </AnswerSlots.Provider>
    </div>
  );
}

/**
 * Assistant message Markdown renderer:
 * - Tier 1: clean concise typography
 * - Tier 2: carded compact tables, 2-column KV metric grids, superscript `[E5]`/`[m42:E5]` citation pills
 * - Default-collapsed amber count bar for unconfirmed / gaps sections
 */
export function MarkdownBlocks({ body, panels }: { body: string; panels?: AnswerPanel[] }) {
  const { t } = useTranslation('assistant');
  const [unconfirmedOpen, setUnconfirmedOpen] = useState(false);

  const { mainBody, unconfirmed } = useMemo(() => splitUnconfirmedSection(body), [body]);

  return (
    <div className="flex min-w-0 flex-col gap-3">
      {(mainBody || !!panels?.length) && <MarkdownContent body={mainBody} panels={panels} />}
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
