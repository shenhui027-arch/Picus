import components from './components.json';

/**
 * Interface blocks (A2UI v1.0) in assistant replies. A reply carries a block as a fenced code block
 * with the language `a2ui` holding a JSON array of protocol messages; the server has checked it and
 * completed it (version, createSurface with the console's catalog) before it is shown. What the person
 * does with a block comes back as their next message: a fenced `a2ui-action` block.
 */

export const catalogId: string = components.catalogId;

/** One protocol message as the processor takes it. */
export type A2uiMessage = { version: '1.0' } & Record<string, unknown>;

type Json = Record<string, unknown>;

const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value);

/**
 * The messages of a block, completed the way the server completes them, or null when the block is
 * not a list of messages (cut off, or written by hand).
 */
export function parseBlock(source: string): A2uiMessage[] | null {
  const text = source.trim();
  if (text === '') return null;
  let list: unknown[];
  try {
    const parsed: unknown = text.startsWith('[') ? JSON.parse(text) : text.split('\n').filter(line => line.trim() !== '').map(line => JSON.parse(line) as unknown);
    list = Array.isArray(parsed) ? parsed : [parsed];
  } catch {
    return null;
  }
  const created = new Set<string>();
  const out: A2uiMessage[] = [];
  for (const item of list) {
    if (!isObject(item)) return null;
    const kind = Object.keys(item).find(key => key !== 'version');
    if (!kind) return null;
    const body = item[kind];
    if (!isObject(body)) return null;
    const surfaceId = typeof body.surfaceId === 'string' && body.surfaceId.trim() !== '' ? body.surfaceId : 'main';
    if (!created.has(surfaceId)) {
      created.add(surfaceId);
      out.push({ version: '1.0', createSurface: { surfaceId, catalogId } });
    }
    if (kind === 'createSurface' || kind === 'deleteSurface') continue;
    out.push({ version: '1.0', [kind]: { ...body, surfaceId } });
  }
  return out.length > 0 ? out : null;
}

/** The readable text of a block, for when it cannot be shown and for copying a reply. */
export function blockText(source: string): string {
  const messages = parseBlock(source) ?? [];
  const lines: string[] = [];
  const cell = (value: unknown) => (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean' ? String(value) : '');
  for (const message of messages) {
    const update = message.updateComponents;
    if (!isObject(update) || !Array.isArray(update.components)) continue;
    for (const c of update.components) {
      if (!isObject(c)) continue;
      switch (c.component) {
        case 'Text':
        case 'Badge':
          if (cell(c.text)) lines.push(cell(c.text));
          break;
        case 'Stat':
          if (cell(c.label) && cell(c.value)) lines.push(`${cell(c.label)}: ${cell(c.value)}${cell(c.unit)}`);
          break;
        case 'KeyValue':
          if (Array.isArray(c.items)) lines.push(c.items.filter(isObject).map(item => `- ${cell(item.label)}: ${cell(item.value)}`).join('\n'));
          break;
        case 'Table':
          if (Array.isArray(c.columns) && Array.isArray(c.rows)) {
            lines.push([c.columns.map(cell).join('\t'), ...c.rows.filter(Array.isArray).map(row => row.map(cell).join('\t'))].join('\n'));
          }
          break;
      }
    }
  }
  return lines.filter(Boolean).join('\n\n');
}

const blockPattern = /^```a2ui[ \t]*\n([\s\S]*?)\n```[ \t]*$/gm;

/** The reply as plain text: each interface block replaced by its readable text. */
export function plainReply(content: string): string {
  if (!content.includes('```a2ui')) return content;
  return content.replace(blockPattern, (_, body: string) => blockText(body)).replace(/\n{3,}/g, '\n\n').trim();
}

/** What the person did with a block, as their message carries it. */
export interface UiAction {
  name: string;
  /** What the button said it does, or its label. */
  label: string;
  context: Record<string, unknown>;
}

const actionOpen = '```a2ui-action\n';

/** The message that reports `action` to the conversation. */
export function actionMessage(action: UiAction): string {
  return `${actionOpen}${JSON.stringify(action)}\n\`\`\``;
}

/** The action a user message reports, or null for a message that was typed. */
export function parseAction(content: string): UiAction | null {
  const text = content.trim();
  if (!text.startsWith(actionOpen) || !text.endsWith('```')) return null;
  try {
    const value: unknown = JSON.parse(text.slice(actionOpen.length, -3));
    if (!isObject(value) || typeof value.name !== 'string') return null;
    return {
      name: value.name,
      label: typeof value.label === 'string' ? value.label : value.name,
      context: isObject(value.context) ? value.context : {},
    };
  } catch {
    return null;
  }
}

/** The component names the messages use, for checking them against the catalog before rendering. */
export function componentNames(messages: readonly A2uiMessage[]): string[] {
  const names = new Set<string>();
  for (const message of messages) {
    const update = message.updateComponents;
    if (!isObject(update) || !Array.isArray(update.components)) continue;
    for (const c of update.components) names.add(isObject(c) && typeof c.component === 'string' ? c.component : '');
  }
  return [...names];
}

/** Media must come from the console's own site: a path such as /api/v1/…, or for an image an embedded picture. */
export function mediaAllowed(messages: readonly A2uiMessage[]): boolean {
  for (const message of messages) {
    const update = message.updateComponents;
    if (!isObject(update) || !Array.isArray(update.components)) continue;
    for (const c of update.components) {
      if (!isObject(c) || !['Image', 'Video', 'AudioPlayer'].includes(String(c.component))) continue;
      const url = c.url;
      if (typeof url !== 'string') return false;
      const sitePath = url.startsWith('/') && !url.startsWith('//') && !/[\s\\]/.test(url);
      const picture = c.component === 'Image' && /^data:image\/(?:png|jpeg|gif|webp);base64,/.test(url);
      if (!sitePath && !picture) return false;
    }
  }
  return true;
}

/** The components that open a modal, as `surfaceId/id`: clicking one opens the modal and sends nothing. */
export function modalTriggers(messages: readonly A2uiMessage[]): Set<string> {
  const out = new Set<string>();
  for (const message of messages) {
    const update = message.updateComponents;
    if (!isObject(update) || !Array.isArray(update.components)) continue;
    for (const c of update.components) {
      if (isObject(c) && c.component === 'Modal' && typeof c.trigger === 'string') out.add(`${String(update.surfaceId)}/${c.trigger}`);
    }
  }
  return out;
}
