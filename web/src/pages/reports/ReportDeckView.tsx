import type { Deck } from './reportDeck';

/**
 * Renders a Deck as fixed 1280 × 720 pages (§6.3 wireframes): print/PDF one page per sheet, and
 * the same markup in the offline HTML. Charts render through the existing chart blocks with the
 * slide-16x9 chart theme; no buttons or relative times.
 */
export function ReportDeckView({ deck }: { deck: Deck }) {
  void deck;
  return null; // TODO(agy)
}
