import { picusBody, picusCrest } from '../../../packages/ui/src/picusPaths';
import { brand, mastheadStock, type Master, type Template } from './deckTemplates';
import { box, type Box } from './pptxLayout';

type Artwork = { svg: string; area: Box };
const svg = (size: string, shapes: string) => '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ' + size + '">' + shapes + '</svg>';
const repeat = (count: number, draw: (t: number, i: number) => string) =>
  Array.from({ length: count }, (_, i) => draw(i / (count - 1), i)).join('');
const n = (value: number) => Number(value.toFixed(2));

// Original, decorative vector plates. They use only a fixed mark and a
// palette, never report text, URLs, service names or fabricated telemetry.
function planes(color: string) {
  const line = 'M 36 238 259 118 466 234 244 354Z';
  return svg('500 490',
    '<g fill="none" stroke="#' + color + '" stroke-width="1.5">' +
    repeat(29, (t, i) => '<path transform="translate(0 ' + n(121 - 232 * t) + ')" d="' + line +
      '" opacity="' + n(0.2 + 0.74 * t) + '"' + (i === 16 || i === 28 ? ' fill="#' + color + '"' : '') + '/>') +
    '<path stroke-width="2" stroke="#' + brand.paper + '" d="M129 128 259 58 382 126 250 197Z M195 128 259 94 317 126 252 161Z"/>' +
    '</g>');
}

function orbit(color: string) {
  return svg('500 470', '<g fill="none" stroke="#' + color + '">' +
    repeat(54, (t, i) => {
      const phase = t * Math.PI * 2;
      const x = 252 + Math.cos(phase) * 102 + Math.sin(phase) * 30;
      const y = 233 + Math.sin(phase) * 105 - Math.cos(phase) * 38;
      const angle = Math.atan2(y - 233, x - 252) * 180 / Math.PI;
      return '<ellipse transform="translate(' + n(x) + ' ' + n(y) + ') rotate(' + n(angle + 62 - 22 * Math.sin(phase * 2)) +
        ')" rx="' + n(98 + Math.cos(phase) * 26) + '" ry="' + n(45 + Math.sin(phase) * 22) +
        '" stroke-width="' + (i % 9 === 0 ? 2.1 : 1.35) + '" opacity="' + n(0.58 + 0.4 * Math.cos(phase * 2)) + '"/>';
    }) + '</g>');
}

function contour(color: string) {
  return svg('1280 216', '<g fill="none" stroke="#' + color + '" stroke-width="1.3">' +
    repeat(32, t => '<path opacity="' + n(.18 + t * .66) + '" d="M -10 ' + n(194 + 14 * t) +
      ' C 393 ' + n(104 + 102 * t) + ' 606 ' + n(319 - t * 88) + ' 909 ' + n(100 + 84 * t) +
      ' S 1152 ' + n(11 + t * 190) + ' 1318 ' + n(54 + t * 110) + '"/>') + '</g>');
}

function artwork(template: Template, master: Master): Artwork[] {
  const { ink, accent } = mastheadStock(template, master);
  const anchor = master === 'Cover' || master === 'Chapter' || master === 'Closing';
  const mark = svg('32 32', '<path fill="#' + ink + '" fill-rule="evenodd" d="' + picusBody +
    '"/><path fill="#' + (ink === accent ? brand.lime : accent) + '" d="' + picusCrest + '"/>');
  const layers = [{ svg: mark, area: anchor ? box(55, 39, 36, 36) : box(48, 20, 24, 24) }];
  if (!anchor) return layers;
  const art = { planes, orbit, contour }[template.graphic](accent);
  layers.push({ svg: art, area: master === 'Cover' ? template.cover.art :
    template.graphic === 'contour' ? box(0, 432, 1280, 216) : box(822, 126, 388, 380) });
  return layers;
}

export function vectorData(source: string) {
  return 'data:image/svg+xml;base64,' + btoa(source);
}


// Both media draw the same marks at the same locations. This layer contains
// branding only and never consumes free-form report fields.
export function masterDesign(template: Template, title: Master) {
  const stock = template.sheets[title];
  const anchor = title !== 'Briefing' && title !== 'Evidence';
  const bars = [{ area: title === 'Cover' ? box(56, 596, 1168, 1) : box(48, 664, 1184, 1), color: stock.line }];
  const masthead = mastheadStock(template, title);
  if (!anchor) {
    if (template.masthead === 'band') bars.push({ area: box(0, 0, 1280, 63), color: masthead.background });
    else bars.push({ area: box(48, 63, 1184, 1), color: stock.line });
    if (template.masthead === 'index') bars.push({ area: box(48, 60, 84, 4), color: stock.accent });
  }
  return { stock, bars, artwork: artwork(template, title),
    wordmark: { color: masthead.ink, area: anchor ? box(98, 32, 161, 50) : box(79, 12, 85, 40), size: anchor ? 28 : 20 } };
}
