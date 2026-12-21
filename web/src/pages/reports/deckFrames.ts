import { brand, mastheadStock, slots, type Template } from './deckTemplates';
import { reportConfirmation, type ReportDoc } from './reportDoc';
import { box, field, linesFor, newPage, rule, text, type Box, type Page } from './pptxLayout';
import { plain, type Translator } from './pptxContent';

export type Context = { doc: ReportDoc; t: Translator; zone: string; template: Template };
export const bold = { bold: true };
export const muted = { color: brand.muted };
export const accent = { color: brand.cobalt, bold: true };
export const inset = (p: Box, dx: number, dy = dx) => box(p.x + dx, p.y + dy, p.w - 2 * dx, p.h - 2 * dy);

export function heading(title: string, section = '', kind: Page['kind'] = 'table', repeated = false): Page {
  const page = newPage(kind === 'appendix' ? 'Evidence' : 'Briefing', plain(title));
  page.kind = kind;
  if (section && section !== title) {
    text(page, section, slots.masthead.section, 16, { ...muted, align: 'right', role: 'heading' }, 14, true);
  }
  text(page, plain(title), slots.masthead.title, 35, { ...bold, role: 'title' }, 24, repeated);
  return page;
}

export function counter(page: Page, index: number, count: number) {
  if (count > 1) text(page, index + ' / ' + count, slots.masthead.counter, 16, { ...muted, role: 'counter' });
}

export function prose(title: string, section: string, body: string[], mono = false): Page[] {
  const size = mono ? 18 : 23;
  const pad = mono ? 25 : 0;
  // Keep a complete paragraph, table key or long identifier together if it
  // fits. Otherwise split only that one record into balanced continuations.
  const max = Math.floor((field.h - 2 * pad) / (size * 1.4));
  const rows: string[][][] = [];
  const heights: number[] = [];
  for (const value of body) {
    if (!value.trim()) continue;
    const lines = linesFor(value, field.w - 2 * pad, size, { mono });
    const count = Math.ceil(lines.length / max);
    const perPage = Math.ceil(lines.length / count);
    for (let i = 0; i < lines.length; i += perPage) {
      const portion = lines.slice(i, i + perPage);
      if (!rows.length || heights.at(-1)! + portion.length > max) {
        rows.push([]);
        heights.push(0);
      }
      rows.at(-1)!.push(portion);
      heights[heights.length - 1] += portion.length;
    }
  }
  // Move whole paragraphs from the penultimate page. Never separate a log
  // entry from its timestamp to correct a nearly empty last page.
  for (let i = rows.length - 1; i > 0; i--) {
    const prev = rows[i - 1];
    while (prev.length > 1) {
      const n = prev.at(-1)!.length;
      if (heights[i] + n > max || heights[i] + n >= heights[i - 1]) break;
      heights[i] += n;
      heights[i - 1] -= n;
      rows[i].unshift(prev.pop()!);
    }
  }
  return rows.map((paragraphs, i) => {
    const chunk = paragraphs.flat();
    const page = heading(title, section, mono ? 'log' : 'table', i > 0);
    if (mono) {
      const h = Math.min(field.h, Math.max(174, Math.ceil(size * 1.4 * chunk.length + pad * 2)));
      const panel = box(field.x, field.y + (field.h - h) / 2, field.w, h);
      rule(page, panel, brand.graphite);
      text(page, chunk.join('\n'), inset(panel, pad), size, { mono: true, color: brand.paper });
    } else if (chunk.length <= 5) {
      page.layout = 'statement';
      rule(page, box(48, 218, 9, 340), brand.cobalt);
      text(page, chunk.join('\n'), box(98, 186, 1095, 409), 38, bold, 22);
    } else {
      text(page, chunk.join('\n'), field, size);
    }
    counter(page, i + 1, rows.length);
    return page;
  });
}

function emphasized(p: Page, ctx: Context) {
  const stock = ctx.template.sheets[p.master];
  return { fg: { bold: true, color: stock.ink }, secondary: { color: stock.secondary }, key: { color: stock.accent, bold: true } };
}

export function cover(ctx: Context) {
  const { doc, template, t: { tr } } = ctx;
  const c = doc.cover;
  const title = plain(c.fullTitle || c.title);
  const p = newPage('Cover', title, c.kind, doc.meta.footerNotice || '');
  p.kind = 'cover';
  const { fg, key, secondary } = emphasized(p, ctx);
  const frame = template.cover;
  text(p, c.classification + '   /   ' + c.status, box(275, 32, 950, 50), 18, { ...secondary, align: 'right' }, 15);
  text(p, c.kind, frame.label, 23, key, 17);
  text(p, title, frame.headline, frame.size, { ...fg, role: 'title' }, 32);
  const secondaryText = [c.object !== '—' && c.object !== c.title && c.object !== c.kind && c.object,
    c.period && [c.period.start, c.period.end].join('  –  ')].filter(Boolean).join('\n');
  text(p, secondaryText, frame.detail, 22, secondary, 16);
  if (doc.meta.aiUnconfirmed || doc.meta.footerNotice) {
    text(p, doc.meta.footerNotice || tr('doc.cover.aiUnconfirmed'), frame.notice, 18, key, 15);
  }
  const confirmation = reportConfirmation(c);
  const info = [
    [tr('doc.cover.reportNo'), c.reportNo + '   /   ' + c.version],
    [tr(c.timestamp.kind === 'published' ? 'doc.cover.publishedAt' : 'doc.cover.generatedAt'), c.timestamp.value],
    [tr(c.review === 'draft' ? 'doc.cover.status' : confirmation ? 'doc.cover.confirmedBy' : 'doc.cover.generatedBy'),
      c.review === 'draft' ? c.reviewLabel || tr('doc.cover.review.draft') : confirmation || c.generatedBy],
  ];
  const steps = [56, 326, 796, 1248];
  info.forEach(([label, value], i) => {
    const x = steps[i], w = steps[i + 1] - x - 24;
    text(p, label, box(x, 606, w, 25), 16, secondary, 14);
    text(p, value, box(x, 634, w, 62), 19, fg, 15);
  });
  return p;
}

export function anchor(ctx: Context, title: string, identifier: string, description = '', closing = false) {
  const p = newPage(closing ? 'Closing' : 'Chapter', title, description);
  p.kind = closing ? 'closing' : 'section';
  const { fg, secondary, key } = emphasized(p, ctx);
  const width = ctx.template.graphic === 'contour' ? 1110 : 724;
  text(p, identifier, box(56, 116, width, 59), closing ? 22 : 38, key, 18);
  text(p, plain(title), box(54, 184, width, 194), 46, { ...fg, role: 'title' }, 26);
  if (description && description !== title) {
    text(p, plain(description), box(56, 396, width, 139), 23, secondary, 17);
  }
  return p;
}

function styleInterior(p: Page, template: Template) {
  const { interior } = template;
  const masthead = mastheadStock(template, p.master);
  for (const item of p.items) {
    // Heatmap text and fills have already been contrast-matched as pairs.
    if ((item.kind === 'text' || item.kind === 'rule') && item.role === 'heatmap') continue;
    if (item.kind === 'text') {
      if (item.role === 'heading' || item.role === 'counter') item.color = masthead.secondary;
      else if (item.color !== brand.paper && item.color !== brand.lime) item.color = interior.semanticInk(item.color || brand.ink);
    } else if (item.kind === 'event') {
      item.color = interior.semanticInk(item.color);
    } else if (item.kind === 'rule') {
      if (interior.series.includes(item.color)) continue;
      if (item.color === brand.line) item.color = interior.line;
      else if (item.color === brand.surface) item.color = interior.panel;
      else if (item.color === brand.cobalt) item.color = template.sheets[p.master].accent;
      else if (item.color !== brand.graphite) item.color = interior.semanticInk(item.color);
    }
  }
}

export function pageFurniture(ctx: Context, pages: Page[]) {
  const { doc, zone, template, t: { tr } } = ctx;
  const ref = [doc.cover.reportNo, doc.cover.version, zone].join('   /   ');
  const notice = doc.meta.footerNotice || (doc.meta.aiUnconfirmed ? tr('doc.cover.aiUnconfirmed') : '');
  pages.forEach((p, i) => {
    p.notes = [...new Set([...p.notes, ref, notice].filter(Boolean).map(plain))];
    if (p.master === 'Cover') return;
    if (p.master === 'Briefing' || p.master === 'Evidence') styleInterior(p, template);
    const stock = template.sheets[p.master];
    const role = 'footer';
    text(p, ref, slots.footer.ref, 15, { color: stock.secondary, role }, 13, true);
    text(p, notice, slots.footer.status, 15, { color: stock.secondary, role }, 13, true);
    text(p, String(i + 1).padStart(2, '0') + '   /   ' + pages.length, slots.footer.page, 16,
      { color: stock.ink, role, bold: true, align: 'right' });
    rule(p, box(48, 662, 1184 * ((i + 1) / pages.length), 3), stock.accent);
  });
}
