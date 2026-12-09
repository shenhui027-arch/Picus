import components from './components.json';

/**
 * Interfaces (A2UI v1.0) in assistant replies. The model shows one by calling the show_ui tool with the
 * interface's components (and the initial data its inputs are bound to); the server has checked them
 * against the catalog, and each successful call is drawn from its step. What the person does with an
 * interface comes back as their next message: a fenced `a2ui-action` block.
 */

export const catalogId: string = components.catalogId;

/** The surface every show_ui call draws: each call has a renderer of its own. */
const surfaceId = 'ui';

/** One protocol message as the processor takes it. */
export type A2uiMessage = { version: '1.0' } & Record<string, unknown>;

type Json = Record<string, unknown>;

const isObject = (value: unknown): value is Json => typeof value === 'object' && value !== null && !Array.isArray(value);

/** The arguments of a show_ui call. */
export interface UiArgs {
  components: Json[];
  data?: Json;
}

/** The arguments of a show_ui step, or null when they are not an interface. */
export function uiArgs(value: unknown): UiArgs | null {
  if (!isObject(value) || !Array.isArray(value.components) || value.components.length === 0 || !value.components.every(isObject)) return null;
  return { components: value.components, data: isObject(value.data) ? value.data : undefined };
}

/** The protocol messages that draw the interface: its surface, its components and their data. */
export function surfaceMessages(args: UiArgs): A2uiMessage[] {
  const messages: A2uiMessage[] = [
    { version: '1.0', createSurface: { surfaceId, catalogId } },
    { version: '1.0', updateComponents: { surfaceId, components: args.components } },
  ];
  if (args.data) messages.push({ version: '1.0', updateDataModel: { surfaceId, value: args.data } });
  return messages;
}

/** The component names the interface uses, for checking them against the catalog before rendering. */
export function componentNames(args: UiArgs): string[] {
  return [...new Set(args.components.map(c => (typeof c.component === 'string' ? c.component : '')))];
}

/** Media must come from the console's own site: a path such as /api/v1/…, or for an image an embedded picture. */
export function mediaAllowed(args: UiArgs): boolean {
  return args.components.every(c => {
    if (!['Image', 'Video', 'AudioPlayer'].includes(String(c.component))) return true;
    const url = c.url;
    if (typeof url !== 'string') return false;
    const sitePath = url.startsWith('/') && !url.startsWith('//') && !/[\s\\]/.test(url);
    const picture = c.component === 'Image' && /^data:image\/(?:png|jpeg|gif|webp);base64,/.test(url);
    return sitePath || picture;
  });
}

/** The components that open a modal: clicking one opens the modal and sends nothing. */
export function modalTriggers(args: UiArgs): Set<string> {
  return new Set(args.components.flatMap(c => (c.component === 'Modal' && typeof c.trigger === 'string' ? [c.trigger] : [])));
}

/** The readable text of an interface, for when it cannot be shown. */
export function uiText(args: UiArgs): string {
  const lines: string[] = [];
  const cell = (value: unknown) => (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean' ? String(value) : '');
  for (const c of args.components) {
    switch (c.component) {
      case 'Text':
      case 'Badge':
        if (cell(c.text)) lines.push(cell(c.text));
        break;
      case 'Chart':
      case 'Diagram':
      case 'Section':
        if (cell(c.title)) lines.push(cell(c.title));
        break;
      case 'Summary':
      case 'Callout':
        lines.push([cell(c.title), cell(c.text)].filter(Boolean).join('：'));
        break;
      case 'CodeBlock':
        lines.push(cell(c.code));
        break;
      case 'Steps':
      case 'Timeline':
        if (Array.isArray(c.items)) lines.push(c.items.filter(isObject).map(item => `- ${[cell(item.time), cell(item.title)].filter(Boolean).join(' ')}`).join('\n'));
        break;
      case 'BarList':
        if (Array.isArray(c.items)) lines.push(c.items.filter(isObject).map(item => `- ${cell(item.label)}: ${cell(item.value)}${cell(c.unit)}`).join('\n'));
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
  return lines.filter(Boolean).join('\n\n');
}

/** What the person did with an interface, as their message carries it. */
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
