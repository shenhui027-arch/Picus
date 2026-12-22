import { DECK_LAYOUT } from './layoutTokens';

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

const TOLERANCE = 2;

function isClipped(el: Element): boolean {
  const style = getComputedStyle(el);
  if (style.overflowY === 'visible' && style.overflowX === 'visible') return false;
  return el.scrollHeight > el.clientHeight + TOLERANCE || el.scrollWidth > el.clientWidth + TOLERANCE;
}

// Compare the actual laid-out text and charts to the template grid at any
// preview scale. Include the cover and agenda, not just body slides.
function checkSlide(slide: Element, page: number, issues: LayoutIssue[]): void {
  const bounds = slide.getBoundingClientRect();
  if (!bounds.width || !bounds.height) return;
  const zoom = bounds.width / DECK_LAYOUT.width;
  const footer = bounds.top + DECK_LAYOUT.footerLineY * zoom;
  const dense = slide.getAttribute('data-slide-rhythm') === 'dense';
  const plots = slide.querySelectorAll('.report-deck-figure-canvas, .report-deck-drawing, .report-deck-table-body, .report-deck-text');
  const found = new Set<LayoutIssueKind>();
  const report = (target: Element, kind: LayoutIssueKind) => {
    if (!found.has(kind)) issues.push({ kind, target, page });
    found.add(kind);
  };
  for (const el of plots) {
    if (isClipped(el)) report(el, 'clipped');
    const rect = el.getBoundingClientRect();
    if (rect.left < bounds.left - TOLERANCE || rect.right > bounds.right + TOLERANCE ||
        rect.top < bounds.top - TOLERANCE || rect.bottom > bounds.bottom + TOLERANCE) report(el, 'outside');
    if (dense && rect.bottom > footer + TOLERANCE && !el.classList.contains('report-deck-footer')) report(el, 'footer');
  }
  const kind = slide.getAttribute('data-slide-kind');
  if (kind === 'figure' || kind === 'board') {
    const content = [...plots].filter(el => !el.matches('.report-deck-text') || el.classList.contains('report-deck-body-text'));
    if (!content.some(el => el.getBoundingClientRect().height >= DECK_LAYOUT.bodyHeight * zoom * 0.25)) report(slide, 'sparse');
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
