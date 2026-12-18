import type { ITheme } from '@xterm/xterm';

/*
 * Colour schemes of the terminal surface.
 *
 * The terminal needs resolved hex values for xterm. Its independent ANSI schemes are
 * plain data. Every scheme here is our own; none is taken from another project's scheme files.
 * The surrounding chrome (bars, panels) still uses the console's tokens.
 */

interface Scheme {
  id: string;
  /** Light schemes get a dark-on-light treatment of the pane chrome. */
  light: boolean;
  theme: ITheme;
  /** Search hits: every match and the current one (#RRGGBB, as the search addon requires). */
  match: string;
  activeMatch: string;
}

function scheme(id: string, light: boolean, ui: { background: string; foreground: string; cursor: string; selection: string; match: string; activeMatch: string }, ansi: string[]): Scheme {
  const [black, red, green, yellow, blue, magenta, cyan, white, brightBlack, brightRed, brightGreen, brightYellow, brightBlue, brightMagenta, brightCyan, brightWhite] = ansi;
  return {
    id,
    light,
    match: ui.match,
    activeMatch: ui.activeMatch,
    theme: {
      background: ui.background,
      foreground: ui.foreground,
      cursor: ui.cursor,
      cursorAccent: ui.background,
      selectionBackground: ui.selection,
      scrollbarSliderBackground: light ? 'rgba(0, 0, 0, 0.18)' : 'rgba(255, 255, 255, 0.14)',
      scrollbarSliderHoverBackground: light ? 'rgba(0, 0, 0, 0.3)' : 'rgba(255, 255, 255, 0.24)',
      scrollbarSliderActiveBackground: light ? 'rgba(0, 0, 0, 0.4)' : 'rgba(255, 255, 255, 0.32)',
      black, red, green, yellow, blue, magenta, cyan, white,
      brightBlack, brightRed, brightGreen, brightYellow, brightBlue, brightMagenta, brightCyan, brightWhite,
    },
  };
}

const tokens = typeof document === 'undefined' ? null : getComputedStyle(document.documentElement);
const terminal = (name: string, fallback: string) => tokens?.getPropertyValue(`--picus-terminal-${name}`).trim() || fallback;

export const schemes: Scheme[] = [
  // The default terminal keeps its dark canvas even inside a light workspace.
  scheme('picus', false, { background: terminal('bg', '#101112'), foreground: terminal('fg', '#f3f4f3'), cursor: terminal('cursor', '#cefa46'), selection: terminal('selection', '#3e4a28'), match: '#4a3d12', activeMatch: '#8a6a10' }, [
    '#30303b', '#f07178', '#7fd88f', '#e8c46a', '#6aa8f0', '#b392f0', '#5ccfc0', '#c8c8d2',
    '#5a5a68', '#ff8f96', '#9cebab', '#f5d78a', '#8cc0ff', '#c9aefc', '#7fe3d6', '#f2f2f7',
  ]),
  // Neutral grey, low contrast for long sessions.
  scheme('graphite', false, { background: '#18191b', foreground: '#c9cbcf', cursor: '#e2e4e8', selection: '#3a3d43', match: '#4b4320', activeMatch: '#86721f' }, [
    '#26282b', '#d9736f', '#8fbf7f', '#d6b56a', '#7fa3cc', '#b38fc2', '#76b7b2', '#bfc1c5',
    '#5d6066', '#ec8a86', '#a6d494', '#e8c983', '#97b9e0', '#c8a6d6', '#8fcdc8', '#eceef1',
  ]),
  // Deep blue night with cool accents.
  scheme('abyss', false, { background: '#0b1220', foreground: '#c3d0e4', cursor: '#7cc4ff', selection: '#1f3a5f', match: '#3d3a18', activeMatch: '#7a6a14' }, [
    '#16213a', '#ef6f7c', '#6fd3a0', '#e6c06b', '#5fa8ff', '#a98bff', '#4fd1e0', '#b8c6dc',
    '#4a5a78', '#ff8d98', '#8ee8b8', '#f4d488', '#86bfff', '#c1aaff', '#7ee3ef', '#eef3fb',
  ]),
  // Moss and bark: a green-leaning dark scheme.
  scheme('grove', false, { background: '#111611', foreground: '#cfd8c6', cursor: '#b5e07a', selection: '#2c3d26', match: '#46401a', activeMatch: '#7d6c16' }, [
    '#1d251c', '#e07a64', '#9ccc6a', '#dcbc5e', '#78a8b8', '#c391a8', '#7cc2a0', '#c2cbb8',
    '#56634f', '#f09580', '#b6e286', '#ecd07c', '#94c0cf', '#d6a9bf', '#98d8b8', '#eef2e8',
  ]),
  // Warm charcoal with amber.
  scheme('ember', false, { background: '#17120f', foreground: '#e3d5c7', cursor: '#ffb35c', selection: '#4a3324', match: '#4d3c16', activeMatch: '#8f6a14' }, [
    '#241c17', '#ec6a5c', '#a9c46c', '#f0b45a', '#79a2c9', '#cf8fb5', '#7cbcae', '#d4c6b8',
    '#665649', '#ff8678', '#c1da86', '#ffca78', '#97badf', '#e2a8ca', '#97d2c4', '#f7ede3',
  ]),
  // Warm off-white paper.
  scheme('paper', true, { background: '#f7f5f0', foreground: '#2e2b28', cursor: '#5b3aee', selection: '#d9d2f5', match: '#f3e3a1', activeMatch: '#e9c45a' }, [
    '#2e2b28', '#c2362b', '#3d7d2a', '#9a6a00', '#2f5fb3', '#8a3fa8', '#1f7d78', '#c9c4bb',
    '#77716a', '#d9483c', '#4f9636', '#b88300', '#3f73cc', '#a352c2', '#2a9690', '#fffdf8',
  ]),
  // Cool light grey-blue.
  scheme('frost', true, { background: '#eef2f7', foreground: '#1f2733', cursor: '#1f6feb', selection: '#c7d7f0', match: '#f1e2a0', activeMatch: '#e2bf4f' }, [
    '#1f2733', '#c8364a', '#2f7d4a', '#8c6b00', '#1f5fbf', '#7a45b8', '#16788a', '#c3ccd8',
    '#6b7686', '#de4a5e', '#3e955c', '#a98200', '#2f74d6', '#9058cf', '#1f90a5', '#ffffff',
  ]),
];

export const defaultScheme = 'picus';

export function schemeById(id: string): Scheme {
  return schemes.find(item => item.id === id) ?? schemes[0];
}

/** Monospace stacks the person may already have; nothing is bundled. `''` follows the console's own stack. */
export const fontStacks = [
  { id: 'system', stack: '' },
  { id: 'cascadia', stack: "'Cascadia Mono', 'Cascadia Code', Consolas, monospace" },
  { id: 'jetbrains', stack: "'JetBrains Mono', 'Cascadia Mono', Consolas, monospace" },
  { id: 'sf', stack: "'SF Mono', Menlo, Monaco, monospace" },
  { id: 'consolas', stack: "Consolas, 'Courier New', monospace" },
  { id: 'ubuntu', stack: "'Ubuntu Mono', 'DejaVu Sans Mono', 'Liberation Mono', monospace" },
  { id: 'fira', stack: "'Fira Code', 'Fira Mono', 'Source Code Pro', monospace" },
] as const;

export type FontId = (typeof fontStacks)[number]['id'];
