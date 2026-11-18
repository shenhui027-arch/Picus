import { useEffect, useState, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';

/**
 * The left half of the sign-in page: three things the product does, each drawn from pieces of the
 * console and paired with one sentence. Scenes take turns; each plays its sequence once when it
 * comes on (the classes and keyframes are in styles.css, "Sign-in showcase").
 *
 * Everything here is an illustration. Names are generic and there are no figures, so nothing can
 * be mistaken for the state of this installation.
 */

type Point = { x: number; y: number };

/** When (ms after the scene comes on) an element starts moving, and optionally for how long. */
const at = (t: number, d?: string) => ({ '--t': t, ...(d ? { '--d': d } : {}) }) as CSSProperties;

/** A link between two tiers: leaves and arrives vertically. */
const curve = (a: Point, b: Point) => {
  const mid = (a.y + b.y) / 2;
  return `M${a.x} ${a.y}C${a.x} ${mid} ${b.x} ${mid} ${b.x} ${b.y}`;
};

/** Rough width of a short label, enough to size the pill behind it: CJK glyphs are square, Latin ones about half as wide. */
const widthOf = (text: string, size: number) => [...text].reduce((width, char) => width + (char.charCodeAt(0) > 0x2e7f ? size : size * 0.56), 0);

function Pill({ right, y, tone, children }: { right: number; y: number; tone: 'bad' | 'warn'; children: string }) {
  const width = widthOf(children, 12.5) + 16;
  return (
    <>
      <rect className={`sc-pill-${tone}`} x={right - width} y={y} width={width} height={21} rx={5} />
      <text className={`sc-pill-${tone}-text`} x={right - width / 2} y={y + 15} textAnchor="middle">{children}</text>
    </>
  );
}

// ---- 1. An alert, the trail pecked down through the layers, a verdict with its evidence ----

const layers = [78, 178, 278, 378];
const trail = [
  { x: 332, y: layers[0], name: 'order-api' },
  { x: 412, y: layers[1], name: 'mysql-order-01' },
  { x: 346, y: layers[2], name: 'db-host-03' },
  { x: 404, y: layers[3], name: 'sw-agg-02' },
];

/** The anonymous estate around the trail: a few dozen nodes per layer, each tied to its nearest neighbours below. */
const estate = (() => {
  let seed = 7;
  const random = () => (seed = (seed * 1664525 + 1013904223) >>> 0) / 4294967296;
  const tiers = layers.map((y, layer) => {
    const dots: Point[] = [];
    for (let x = -260 + random() * 30; x < 980; x += 40 + random() * 30) {
      // Keep the trail's own node, and the name beside it, clear.
      if (x > trail[layer].x - 30 && x < trail[layer].x + (layer === 0 ? 30 : 168)) continue;
      dots.push({ x: Math.round(x), y: Math.round(y + (random() - 0.5) * 26) });
    }
    return dots;
  });
  const links: string[] = [];
  tiers.slice(0, -1).forEach((dots, layer) => {
    const below = [...tiers[layer + 1], trail[layer + 1]];
    for (const dot of dots) {
      const nearest = below.map(target => ({ target, gap: Math.abs(target.x - dot.x) })).sort((p, q) => p.gap - q.gap);
      links.push(curve(dot, nearest[0].target));
      if (random() < 0.5 && nearest[1].gap < 120) links.push(curve(dot, nearest[1].target));
    }
  });
  return { dots: tiers.flat(), links };
})();

function Investigate() {
  const { t } = useTranslation('auth', { keyPrefix: 'showcase' });
  const start = 760;
  const hop = 430; // one hop: the line is drawn, then the node is pecked
  const verdict = start + 3 * hop + 380;
  const card = { x: 452, y: 296, width: 232 };
  return (
    <>
      <defs>
        <linearGradient id="sc-ink" gradientUnits="userSpaceOnUse" x1="0" y1={layers[0]} x2="0" y2={layers[1] + 12}>
          <stop offset="0" className="sc-stop-bad" />
          <stop offset="1" className="sc-stop-brand" />
        </linearGradient>
      </defs>
      {estate.links.map((d, i) => <path key={i} className="sc-link" d={d} />)}
      {estate.dots.map((dot, i) => <circle key={i} className="sc-dot" cx={dot.x} cy={dot.y} r={3} />)}

      <g className="sc-in" style={at(150)}>
        <rect className="sc-card" x={44} y={34} width={226} height={88} rx={10} />
        <circle className="sc-bad" cx={64} cy={57} r={4} />
        <text className="sc-mono" x={78} y={62}>{trail[0].name}</text>
        <Pill right={256} y={46} tone="bad">{t('alerting')}</Pill>
        <path className="sc-rule" d="M60 104H254" />
        <path className="sc-bad-line sc-draw" pathLength={1} style={at(420)} d="M60 100 86 98 108 101 130 97 152 99 172 94 190 96 206 78 220 84 236 74 254 76" />
      </g>
      <path className="sc-lead-bad sc-draw" pathLength={1} style={at(620)} d={`M270 ${layers[0]}H324`} />

      {trail.slice(0, -1).map((node, i) => (
        <path key={node.name} className="sc-trail sc-draw" pathLength={1} style={at(start + 120 + i * hop)} d={curve(node, trail[i + 1])} />
      ))}
      {trail.map((node, i) => {
        const when = start + (i === 0 ? 0 : i * hop + 20);
        if (i === trail.length - 1) {
          return (
            <g key={node.name}>
              <circle className="sc-ring sc-far sc-lock" cx={node.x} cy={node.y} r={20} style={at(when + 180)} />
              <circle className="sc-ring sc-lock" cx={node.x} cy={node.y} r={12} style={at(when + 120)} />
              <circle className="sc-core sc-pop" cx={node.x} cy={node.y} r={5.5} style={at(when)} />
            </g>
          );
        }
        return (
          <g key={node.name}>
            <g className={`sc-pop ${i === 0 ? 'sc-origin' : ''}`} style={at(when)}>
              <circle className="sc-hole" cx={node.x} cy={node.y} r={6} />
              <circle className="sc-core" cx={node.x} cy={node.y} r={2.25} />
            </g>
            {i > 0 && <text className="sc-mono sc-quiet sc-in" style={at(when + 60)} x={node.x + 18} y={node.y + 5}>{node.name}</text>}
          </g>
        );
      })}

      <path className="sc-lead sc-draw" pathLength={1} style={at(verdict - 80)} d={`M424 ${layers[3]}H${card.x}`} />
      <g className="sc-in" style={at(verdict)}>
        <rect className="sc-card" x={card.x} y={card.y} width={card.width} height={146} rx={10} />
        <text className="sc-caption" x={card.x + 16} y={card.y + 27}>{t('rootCause')}</text>
        <Pill right={card.x + card.width - 14} y={card.y + 12} tone="warn">{t('unconfirmed')}</Pill>
        <text className="sc-mono" x={card.x + 16} y={card.y + 55}>{trail[3].name}<tspan className="sc-slash"> / </tspan>Eth1/12</text>
        <path className="sc-rule" d={`M${card.x + 16} ${card.y + 70}H${card.x + card.width - 16}`} />
      </g>
      {[118, 150, 96].map((length, i) => {
        const y = card.y + 90 + i * 19;
        const when = verdict + 260 + i * 170;
        return (
          <g key={length}>
            <path className="sc-tick sc-draw" pathLength={1} style={at(when, 'var(--motion-base)')} d={`M${card.x + 17} ${y}l3.5 3.5 6-7`} />
            <rect className="sc-skeleton sc-grow" style={at(when + 40)} x={card.x + 36} y={y - 4} width={length} height={7} rx={3.5} />
          </g>
        );
      })}
    </>
  );
}

// ---- 2. The estate discovers itself, tier by tier, then shows whom a fault reaches ----

const switches: Point[] = [{ x: 250, y: 388 }, { x: 470, y: 388 }];
const hosts: Point[] = [110, 222, 334, 446, 558].map(x => ({ x, y: 262 }));
const services: Point[] = [80, 196, 312, 428, 544, 640].map((x, i) => ({ x, y: 116 + (i % 2) * 14 }));
const uplinks = [[0, 0], [1, 0], [2, 0], [2, 1], [3, 1], [4, 1]]; // host → switch
const placements = [[0, 0], [1, 0], [1, 1], [2, 2], [3, 2], [3, 3], [4, 3], [5, 4]]; // service → host
const calls = [[0, 1], [1, 2], [2, 3], [4, 3], [5, 4]]; // caller → callee
const faulty = 2; // the host that fails
const reached = [{ service: 2, when: 3050 }, { service: 3, when: 3050 }, { service: 1, when: 3250 }, { service: 0, when: 3400 }];

const arc = (from: Point, to: Point) => {
  const top = Math.min(from.y, to.y) - 34;
  return `M${from.x} ${from.y - 16}C${from.x} ${top} ${to.x} ${top} ${to.x} ${to.y - 16}`;
};
const hostGlyph = (n: Point) => `M${n.x - 10} ${n.y - 9}h20M${n.x - 10} ${n.y}h20M${n.x - 10} ${n.y + 9}h20`;

function ServiceChip({ node, index, tone }: { node: Point; index: number; tone: 'ok' | 'warn' }) {
  return (
    <>
      <rect className={tone === 'warn' ? 'sc-node sc-reached' : 'sc-node'} x={node.x - 34} y={node.y - 16} width={68} height={32} rx={16} />
      <circle className={`sc-${tone}`} cx={node.x - 20} cy={node.y} r={3.5} />
      <rect className="sc-skeleton" x={node.x - 10} y={node.y - 3.5} width={30 - (index % 3) * 5} height={7} rx={3.5} />
    </>
  );
}

function Discover() {
  const { t } = useTranslation('auth', { keyPrefix: 'showcase' });
  const legend = { x: 566, y: 348 };
  return (
    <>
      <path className="sc-scan" style={at(200)} d="M20 70H700" />
      <path className="sc-net sc-solid sc-draw" pathLength={1} style={at(1250)} d={`M${switches[0].x + 24} 388H${switches[1].x - 24}`} />
      {uplinks.map(([host, sw], i) => <path key={i} className="sc-net sc-in" style={at(1150 + i * 60)} d={curve({ x: hosts[host].x, y: 284 }, { x: switches[sw].x, y: 371 })} />)}
      {placements.map(([service, host], i) => <path key={i} className="sc-runs sc-in" style={at(1500 + i * 50)} d={curve({ x: services[service].x, y: services[service].y + 16 }, { x: hosts[host].x, y: 240 })} />)}
      {calls.map(([from, to], i) => <path key={i} className="sc-call sc-draw" pathLength={1} style={at(1950 + i * 90)} d={arc(services[from], services[to])} />)}

      {switches.map((node, i) => (
        <g key={i} className="sc-pop" style={at(350 + i * 90)}>
          <rect className="sc-node" x={node.x - 24} y={node.y - 17} width={48} height={34} rx={8} />
          <path className="sc-glyph" d={`M${node.x - 12} ${node.y - 4}h24M${node.x - 12} ${node.y + 4}h24M${node.x - 7} ${node.y - 4}v-3M${node.x} ${node.y - 4}v-3M${node.x + 7} ${node.y - 4}v-3`} />
        </g>
      ))}
      {hosts.map((node, i) => (
        <g key={i} className="sc-pop" style={at(650 + i * 70)}>
          <rect className="sc-node" x={node.x - 20} y={node.y - 22} width={40} height={44} rx={8} />
          <path className="sc-glyph" d={hostGlyph(node)} />
        </g>
      ))}
      <g className="sc-in" style={at(2750)}>
        <rect className="sc-node sc-failed" x={hosts[faulty].x - 20} y={hosts[faulty].y - 22} width={40} height={44} rx={8} />
        <path className="sc-glyph sc-failed-glyph" d={hostGlyph(hosts[faulty])} />
      </g>
      {services.map((node, i) => <g key={i} className="sc-pop" style={at(1000 + i * 70)}><ServiceChip node={node} index={i} tone="ok" /></g>)}

      {[2, 3].map(service => <path key={service} className="sc-reach sc-in" style={at(2950)} d={curve({ x: services[service].x, y: services[service].y + 16 }, { x: hosts[faulty].x, y: 240 })} />)}
      <path className="sc-reach sc-draw" pathLength={1} style={at(3170)} d={arc(services[2], services[1])} />
      <path className="sc-reach sc-draw" pathLength={1} style={at(3320)} d={arc(services[1], services[0])} />
      {reached.map(({ service, when }) => <g key={service} className="sc-in" style={at(when)}><ServiceChip node={services[service]} index={service} tone="warn" /></g>)}

      <g className="sc-in" style={at(2300)}>
        <path className="sc-net" d={`M${legend.x} ${legend.y}h26`} />
        <text className="sc-label" x={legend.x + 36} y={legend.y + 4.5}>{t('networkLink')}</text>
        <path className="sc-call" d={`M${legend.x} ${legend.y + 24}h26`} />
        <text className="sc-label" x={legend.x + 36} y={legend.y + 28.5}>{t('serviceCall')}</text>
      </g>
      <g className="sc-in" style={at(3050)}>
        <path className="sc-reach" d={`M${legend.x} ${legend.y + 48}h26`} />
        <text className="sc-label" x={legend.x + 36} y={legend.y + 52.5}>{t('affected')}</text>
      </g>
    </>
  );
}

// ---- 3. One service, three kinds of signal, one moment in time ----

const panel = { x: 60, width: 600 };
const chart = { top: 92, height: 118 };
const baseline = chart.top + chart.height;
const moment = 15; // the sample every signal agrees on
const errors = [0, 4, 2, 6, 3, 7, 5, 8, 6, 9, 8, 12, 10, 14, 26, 58, 84, 72, 80, 66, 74];
const throughput = [18, 20, 17, 21, 19, 22, 20, 23, 21, 22, 20, 24, 22, 23, 21, 16, 9, 12, 10, 13, 11];
const sampleX = (i: number) => panel.x + (panel.width / (errors.length - 1)) * i;
const line = (points: number[][]) => points.map(([x, y], i) => `${i ? 'L' : 'M'}${x.toFixed(1)} ${y.toFixed(1)}`).join('');
const errorLine = line(errors.map((value, i) => [sampleX(i), baseline - 14 - value]));
const throughputLine = line(throughput.map((value, i) => [sampleX(i), baseline - 30 - value * 2.2]));
const logRows = [330, 250, 392, 438, 286];
const spans: [offset: number, length: number, kind: string][] = [[0, 560, ''], [28, 300, ''], [44, 96, ''], [150, 388, 'sc-span-slow'], [176, 330, 'sc-span-bad']];

function Observe() {
  const { t } = useTranslation('auth', { keyPrefix: 'showcase' });
  let tabRight = panel.x + panel.width;
  const tabs = [t('traces'), t('logs'), t('metrics')].map(label => {
    const width = widthOf(label, 13) + 20;
    const tab = { label, x: tabRight - width, width };
    tabRight -= width + 6;
    return tab;
  });
  return (
    <>
      <defs>
        <linearGradient id="sc-wash" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" className="sc-stop-info" stopOpacity={0.22} />
          <stop offset="1" className="sc-stop-info" stopOpacity={0} />
        </linearGradient>
      </defs>
      <g className="sc-in" style={at(120)}>
        <rect className="sc-card" x={panel.x - 20} y={34} width={panel.width + 40} height={408} rx={12} />
        <circle className="sc-warn" cx={panel.x + 4} cy={62} r={4} />
        <text className="sc-mono" x={panel.x + 18} y={67}>order-api</text>
      </g>
      {tabs.map((tab, i) => (
        <g key={tab.label} className="sc-in" style={at(220 + i * 40)}>
          <rect className="sc-tab" x={tab.x} y={49} width={tab.width} height={25} rx={6} />
          <text className="sc-label sc-tab-text" x={tab.x + tab.width / 2} y={66} textAnchor="middle">{tab.label}</text>
        </g>
      ))}

      {[1, 2, 3].map(i => <path key={i} className="sc-rule" d={`M${panel.x} ${chart.top + (chart.height / 4) * i}H${panel.x + panel.width}`} />)}
      <path className="sc-axis" d={`M${panel.x} ${baseline}H${panel.x + panel.width}`} />
      <path className="sc-in" style={at(1500)} fill="url(#sc-wash)" d={`${errorLine}L${panel.x + panel.width} ${baseline}L${panel.x} ${baseline}Z`} />
      <path className="sc-series-brand sc-draw" pathLength={1} style={at(520, 'calc(var(--motion-slow) * 3.5)')} d={throughputLine} />
      <path className="sc-series-info sc-draw" pathLength={1} style={at(420, 'calc(var(--motion-slow) * 3.5)')} d={errorLine} />

      {logRows.map((length, i) => {
        const y = 236 + i * 21;
        const hot = i === 3;
        return (
          <g key={i} className="sc-in" style={at(900 + i * 70)}>
            {hot && <rect className="sc-log-hot" x={panel.x - 8} y={y - 3} width={panel.width + 16} height={19} rx={5} />}
            <rect className={hot ? 'sc-bad' : 'sc-dot'} x={panel.x} y={y + 3} width={3} height={7} rx={1.5} />
            <rect className="sc-skeleton" x={panel.x + 12} y={y + 3} width={46} height={7} rx={3.5} />
            <rect className={hot ? 'sc-log-hot-text' : 'sc-skeleton'} x={panel.x + 70} y={y + 3} width={length} height={7} rx={3.5} />
          </g>
        );
      })}

      {spans.map(([offset, length, kind], i) => (
        <rect key={i} className={`${kind || 'sc-span'} sc-grow`} style={at(1250 + i * 90)} x={panel.x + offset} y={358 + i * 15} width={length} height={9} rx={4.5} />
      ))}

      <g className="sc-slide" style={at(1850)}>
        <path className="sc-cursor" d={`M${sampleX(moment)} 84V430`} />
        <circle className="sc-bad" cx={sampleX(moment)} cy={baseline - 14 - errors[moment]} r={3.5} />
      </g>
    </>
  );
}

// ---- The panel around the window: paper-cut shapes and the woodpecker ----

function Shapes() {
  return (
    <svg aria-hidden className="sc-shapes" viewBox="0 0 650 680" preserveAspectRatio="xMidYMid slice">
      <circle className="sc-deep" cx={0} cy={0} r={168} />
      <circle className="sc-warm" cx={612} cy={62} r={58} />
      {[0, 1, 2, 3].flatMap(row => [0, 1, 2, 3, 4].map(column => <circle key={`${row}-${column}`} className="sc-tint" cx={438 + column * 18} cy={30 + row * 18} r={3} />))}
      <path className="sc-sun" d="M650 452 588 514 650 576Z" />
      <path className="sc-cool" d="M470 680a74 74 0 0 1 148 0Z" />
    </svg>
  );
}

/** Picus itself: a woodpecker braced on the edge of the window, pecking at what is inside. */
function Woodpecker() {
  return (
    <svg className="sc-bird" viewBox="0 0 140 190">
      {/* tail braced against the frame, then body, belly and wing */}
      <path className="sc-deep" d="M60 140 86 134l14 50-15 3Z" />
      <path className="sc-deep" d="M94 60c12 26 9 62-9 84l-24 4C38 122 38 82 62 58Z" />
      <path className="sc-paper" d="M93 66c9 22 7 54-7 74-3-24-1-52 7-74Z" />
      <path className="sc-tint" d="M58 70c-16 22-14 52 2 72 10-22 10-50-2-72Z" />
      <path className="sc-barring" d="M52 96h9M52 108h10M54 120h8" />
      <path className="sc-claw" d="M96 102l38-4M96 122l38 2" />
      <g className="sc-bird-head">
        <path className="sc-warm" d="M96 27C82 6 58 6 40 22c14-1 22 6 27 20Z" />
        <circle className="sc-paper" cx={86} cy={45} r={20} />
        <path className="sc-warm" d="M103 34a20 20 0 0 0-36 3c10-8 23-10 36-3Z" />
        <path className="sc-deep" d="M90 56l16-4-4 8-10 2Z" />
        <circle className="sc-deep" cx={93} cy={41} r={3.8} />
        <circle className="sc-paper" cx={94.4} cy={39.6} r={1.2} />
        <path className="sc-sun" d="M104 38l35 9-36 7Z" />
      </g>
    </svg>
  );
}

const scenes = [
  { key: 'investigate', Drawing: Investigate, dwell: 8200 },
  { key: 'discover', Drawing: Discover, dwell: 8200 },
  { key: 'observe', Drawing: Observe, dwell: 7600 },
] as const;

export function Showcase() {
  const { t } = useTranslation('auth', { keyPrefix: 'showcase' });
  const [active, setActive] = useState(0);
  // Scenes stop taking turns while the pointer or the keyboard focus is on the showcase.
  const [held, setHeld] = useState(false);

  useEffect(() => {
    if (held || matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    const timer = setTimeout(() => setActive(current => (current + 1) % scenes.length), scenes[active].dwell);
    return () => clearTimeout(timer);
  }, [active, held]);

  return (
    <section
      className="showcase"
      onPointerEnter={() => setHeld(true)}
      onPointerLeave={() => setHeld(false)}
      onFocus={() => setHeld(true)}
      onBlur={() => setHeld(false)}
    >
      <Shapes />
      <div aria-hidden className="sc-stage">
        <div className="sc-window">
          <div className="sc-chrome"><i /><i /><i /></div>
          <div className="sc-screen">
            {scenes.map(({ key, Drawing }, i) => (
              <svg key={key} viewBox="0 0 720 470" className={`sc-scene ${i === active ? 'sc-on' : ''}`}>
                <Drawing />
              </svg>
            ))}
          </div>
          {/* Re-keyed, so it pecks again each time the scene changes. */}
          <Woodpecker key={active} />
        </div>
      </div>
      {/* The sayings share one cell, so the tallest (a line that wraps) sets the height and nothing below moves. */}
      <div className="mt-7 grid">
        {scenes.map(({ key }, i) => (
          <div key={key} aria-hidden={i !== active} className={`sc-saying col-start-1 row-start-1 ${i === active ? 'sc-on' : ''}`}>
            <p className="text-[26px] font-semibold leading-9 tracking-[-0.014em] text-white">{t(`scenes.${key}`)}</p>
          </div>
        ))}
      </div>
      <div className="relative mt-6 flex h-2 items-center gap-2">
        {scenes.map(({ key, dwell }, i) => (
          <button
            key={key}
            type="button"
            aria-label={t(`scenes.${key}`)}
            aria-current={i === active}
            onClick={() => setActive(i)}
            className={`sc-turn ${i === active ? 'sc-on' : ''} ${held ? 'sc-held' : ''}`}
            style={{ '--dwell': `${dwell}ms` } as CSSProperties}
          />
        ))}
      </div>
    </section>
  );
}
