const fence = /^\s*(`{3,}(?!.*`)|~{3,})/;
const listStart = /^ {0,3}(?:[-*+]|\d{1,9}[.)])(?:\s|$)/;
const indented = /^(?: {2,}|\t)\S/;

/**
 * Splits Markdown into the blocks it is rendered from, so a finished block can be kept as it is while the last one grows.
 * It cuts at blank lines only: a table, a quote or a list stays whole, and so does a fenced code block (an unclosed one
 * runs to the end, so it is the last block). A block that starts with a list marker or an indent belongs to the block
 * before it (a list split by a blank line would restart its numbering). Cutting never changes the rendering, since
 * the source is the same lines.
 */
export function splitBlocks(text: string): string[] {
  const lines = text.split('\n');
  const blocks: string[] = [];
  let start = -1;
  let end = -1;
  let open = '';
  const flush = () => {
    if (start >= 0) blocks.push(lines.slice(start, end + 1).join('\n'));
    start = -1;
  };
  lines.forEach((line, index) => {
    const mark = fence.exec(line)?.[1];
    if (open === '') {
      if (line.trim() === '') return;
      if (start >= 0 && index - end > 1 && !listStart.test(line) && !indented.test(line)) flush();
      if (start < 0) start = index;
      if (mark) open = mark;
    } else if (mark && mark[0] === open[0] && mark.length >= open.length && line.trim() === mark) {
      open = '';
    }
    end = index;
  });
  flush();
  return blocks;
}
