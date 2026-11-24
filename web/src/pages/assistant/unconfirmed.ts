export interface UnconfirmedSection {
  title: string;
  body: string;
  itemCount: number;
}

const UNCONFIRMED_HEADING_RE =
  /^\s{0,3}#{1,4}\s+(.+?(?:未能确认|无法确认|尚不能确认|无法验证|调查盲区|证据盲区|信息缺口|unconfirmed|cannot confirm|unable to confirm|blind spots?|gaps?).*?)\s*$/i;

const ANY_HEADING_RE = /^\s{0,3}(#{1,4})\s+/;
const FENCE_RE = /^\s{0,3}(?:```|~~~)/;

function countSectionItems(sectionBody: string): number {
  const lines = sectionBody.split(/\r?\n/);
  let bullets = 0;
  let nonEmpty = 0;
  for (const raw of lines) {
    const line = raw.trim();
    if (!line || line === '---' || line === '***') continue;
    nonEmpty += 1;
    if (/^(?:[-*+]|\d+\.)\s+/.test(line)) {
      bullets += 1;
    }
  }
  return bullets > 0 ? bullets : nonEmpty > 0 ? 1 : 0;
}

/**
 * Separates a Markdown section covering unconfirmed items / investigation gaps from the main body
 * so the chat bubble can fold low-confidence gaps behind a compact count pill by default.
 */
export function splitUnconfirmedSection(markdown: string): {
  mainBody: string;
  unconfirmed: UnconfirmedSection | null;
} {
  if (!markdown) return { mainBody: '', unconfirmed: null };
  const lines = markdown.split(/\r?\n/);
  let inFence = false;
  let startLine = -1;
  let startLevel = 0;
  let headingTitle = '';
  let endLine = lines.length;

  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i];
    if (FENCE_RE.test(line)) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;

    if (startLine === -1) {
      const m = line.match(UNCONFIRMED_HEADING_RE);
      if (m) {
        startLine = i;
        headingTitle = m[1].trim();
        const hashes = line.trim().match(/^#{1,4}/)?.[0].length ?? 2;
        startLevel = hashes;
      }
      continue;
    }

    const hMatch = line.match(ANY_HEADING_RE);
    if (hMatch && hMatch[1].length <= startLevel) {
      endLine = i;
      break;
    }
  }

  if (startLine === -1) {
    return { mainBody: markdown, unconfirmed: null };
  }

  const sectionBody = lines.slice(startLine + 1, endLine).join('\n').trim();
  if (!sectionBody) {
    return { mainBody: markdown, unconfirmed: null };
  }

  const mainLines = [...lines.slice(0, startLine), ...lines.slice(endLine)];
  const mainBody = mainLines.join('\n').replace(/\n{3,}/g, '\n\n').trim();

  return {
    mainBody,
    unconfirmed: {
      title: headingTitle,
      body: sectionBody,
      itemCount: countSectionItems(sectionBody),
    },
  };
}
