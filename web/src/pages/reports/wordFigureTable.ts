import { blockQuality } from './exportPlan';
import { figureSheet } from './figureSheet';
import type { Translator } from './pptxContent';
import type { ResolvedBlock } from './types';
import { buildStyledTable, type DocxFileChild, type DocxModule, INK_70 } from './wordStyles';

export function wordFigureFallback(docx: DocxModule, block: ResolvedBlock, t: Translator, zone: string, contentWidthTwips: number) {
  const { tr } = t;
  // A frozen diagram or operations view is already followed by its numbered table.
  const table = figureSheet(block, t, zone);
  const notes = [tr('export.imageMissing')];
  if (block.type !== 'table') {
    const quality = blockQuality(block);
    if (!table?.rows.length) notes.push(tr('blocks.missingData'));
    if (quality.partial) notes.push(tr('export.partialData'));
    if (quality.truncated) notes.push(tr('blocks.truncated'));
  }
  const result: DocxFileChild[] = [new docx.Paragraph({
    keepNext: true, spacing: { after: 60 },
    children: [new docx.TextRun({ text: notes.join(' · '), size: 18, color: INK_70 })],
  })];
  if (table?.rows.length) result.push(buildStyledTable(docx, { ...table, contentWidthTwips }));
  return result;
}
