/**
 * Pre-export layout check: measures the rendered print preview and lists what would look broken on
 * paper — clipped content, content running into the footer or past the content field, and slides that
 * are mostly empty. It reads layout only (no rendering), so it runs after charts have been placed.
 */

export type LayoutIssueKind = 'clipped' | 'footer' | 'outside' | 'sparse';

export interface LayoutIssue {
  kind: LayoutIssueKind;
  /** 1-based slide number; absent for the A4 document, which paginates at print time. */
  page?: number;
  target: Element;
}

/** Content using under this share of a slide's body height reads as an empty slide. */
const SPARSE_RATIO = 0.4;
/** Sub-pixel rounding and borders; anything within this is not a real overflow. */
const TOLERANCE = 2;

const CLIP_SELECTORS = [
  '.report-deck-table-body',
  '.report-deck-board-cell',
  '.report-deck-log-body',
  '.report-deck-figure-canvas',
  '.report-deck-panel',
].join(',');

const CONTENT_SLIDES = new Set(['figure', 'table', 'board', 'log', 'actions', 'appendix', 'summary']);

function isClipped(el: Element): boolean {
  const style = getComputedStyle(el);
  if (style.overflowY === 'visible' && style.overflowX === 'visible') return false;
  return el.scrollHeight > el.clientHeight + TOLERANCE || el.scrollWidth > el.clientWidth + TOLERANCE;
}

/** Bottom edge of the laid-out content inside `body`, from its direct children. */
function contentBottom(body: Element): number {
  let bottom = body.getBoundingClientRect().top;
  for (const child of Array.from(body.children)) {
    const rect = child.getBoundingClientRect();
    if (rect.height > 0) bottom = Math.max(bottom, rect.top + contentHeight(child));
  }
  return bottom;
}

/** Lowest drawn content in a stretched panel: its leaf elements, not the stretched boxes around them. */
function leafBottom(panel: Element): number {
  let bottom = panel.getBoundingClientRect().top;
  for (const el of Array.from(panel.querySelectorAll('*'))) {
    if (el.childElementCount > 0) continue;
    const rect = el.getBoundingClientRect();
    if (rect.height > 0) bottom = Math.max(bottom, rect.bottom);
  }
  return bottom;
}

/** Height actually used by a stretched grid/flex container: the lowest descendant panel, not the container box. */
function contentHeight(el: Element): number {
  const top = el.getBoundingClientRect().top;
  const panels = el.querySelectorAll('.report-deck-panel, .report-deck-board-cell, figure, table, ol, ul, dl');
  if (panels.length === 0) return el.getBoundingClientRect().height;
  let bottom = top;
  for (const panel of Array.from(panels)) {
    const inner = panel.querySelector('tbody, ol, ul, dl, .report-deck-figure-canvas');
    bottom = Math.max(bottom, inner ? inner.getBoundingClientRect().bottom : leafBottom(panel));
  }
  return bottom - top;
}

function checkSlide(slide: Element, page: number, issues: LayoutIssue[]): void {
  const kind = slide.getAttribute('data-slide-kind') ?? '';
  if (!CONTENT_SLIDES.has(kind)) return;
  const body = slide.querySelector('.report-deck-body');
  if (!body) return;
  const bodyRect = body.getBoundingClientRect();
  if (bodyRect.height <= 0) return;

  const clipped = Array.from(slide.querySelectorAll(CLIP_SELECTORS)).find(isClipped);
  if (clipped) issues.push({ kind: 'clipped', page, target: clipped });

  const footer = slide.querySelector('.report-deck-footer');
  const footerTop = footer?.getBoundingClientRect().top;
  const panels = Array.from(body.querySelectorAll('.report-deck-panel, .report-deck-board-cell'));
  const intoFooter = footerTop !== undefined && panels.find(el => el.getBoundingClientRect().bottom > footerTop + TOLERANCE);
  if (intoFooter) issues.push({ kind: 'footer', page, target: intoFooter });

  const outside = panels.find(el => {
    const rect = el.getBoundingClientRect();
    return rect.left < bodyRect.left - TOLERANCE || rect.right > bodyRect.right + TOLERANCE;
  });
  if (outside) issues.push({ kind: 'outside', page, target: outside });

  // An appendix is a reference list: its length follows the data, so a short one is not a layout fault.
  if (kind !== 'summary' && kind !== 'actions' && kind !== 'appendix') {
    const used = contentBottom(body) - bodyRect.top;
    if (used < bodyRect.height * SPARSE_RATIO) issues.push({ kind: 'sparse', page, target: slide });
  }
}

function checkDocument(root: Element, issues: LayoutIssue[]): void {
  // The sheet's padding is the page margin: content past it would print into the margin.
  const sheetRect = root.getBoundingClientRect();
  const style = getComputedStyle(root);
  const left = sheetRect.left + (parseFloat(style.paddingLeft) || 0);
  const right = sheetRect.right - (parseFloat(style.paddingRight) || 0);
  const blocks = root.querySelectorAll('figure, table, pre, .report-doc-block');
  for (const el of Array.from(blocks)) {
    const rect = el.getBoundingClientRect();
    if (rect.width === 0) continue;
    if (rect.right > right + TOLERANCE || rect.left < left - TOLERANCE) {
      issues.push({ kind: 'outside', target: el });
    } else if (isClipped(el) && el.scrollWidth > el.clientWidth + TOLERANCE) {
      issues.push({ kind: 'clipped', target: el });
    }
  }
}

/** Measures the rendered preview under `root` and lists layout problems, slides in page order. */
export function checkReportLayout(root: Element, layout: 'document' | 'slides'): LayoutIssue[] {
  const issues: LayoutIssue[] = [];
  if (layout === 'slides') {
    root.querySelectorAll('.report-deck-slide').forEach((slide, idx) => {
      const page = Number(slide.getAttribute('data-slide-number')) || idx + 1;
      checkSlide(slide, page, issues);
    });
  } else {
    checkDocument(root, issues);
  }
  return issues;
}
