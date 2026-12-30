import { useEffect, useRef, useSyncExternalStore } from 'react';
import { maxFollowups, type ReportSelectionRef, type PageSelectionRef } from '../genui/selection';

/**
 * The assistant drawer's state, shared between the shell (which draws the drawer) and the pages
 * (which say what they are showing and may open the drawer about it). A page needs nothing from the
 * shell but this module: no provider, and a page that never calls it works as before.
 */

/** The kinds of object a page can declare; the server accepts exactly these. */
export type SubjectKind = 'service' | 'incident' | 'device' | 'topology_node' | 'kube_workload' | 'middleware' | 'log_query' | 'metric_query';

/** What the reader is looking at. Sent with a message as data, so the model knows what "this" is. */
export interface PageSubject {
  kind: SubjectKind;
  /** The stable identifier a tool can query with: a service name, an incident id, a device id, "cluster/namespace/kind/name", a middleware instance's topology node id, the query text. */
  id: string;
  /** What the chip above the input shows. */
  name: string;
  /** The time window the page is showing, as ISO timestamps. */
  range?: { from: string; to: string };
  /** Set by the store when `id` is longer than the server takes: the chip says so and no message carries the object. */
  tooLong?: boolean;
}

export type TrendAttachment = ({ page: PageSelectionRef['page'] } | ReportSelectionRef) & {
  key: string;
  label: string;
  detail: string;
}

type TrendPrompt = { seq: number; trends: TrendAttachment[]; onAccepted?: () => void };
export type DockPrompt = { seq: number; text: string } | TrendPrompt;

interface DockState {
  session: number;
  open: boolean;
  /** The object a message would carry: the one a quick question named, else the page's; null once removed. */
  subject: PageSubject | null;
  /** A question to put in the input (never sent on its own); `seq` changes with every request. */
  prompt: DockPrompt | null;
  /** The conversation open in the drawer; undefined is a blank new one. */
  conversation: string | undefined;
}

/** The drawer's conversation id is kept for the tab under this key. */
const dockStorageKey = 'picus.assistant.dock';

function storedConversation(): string | undefined {
  try {
    return sessionStorage.getItem(dockStorageKey) ?? undefined;
  } catch {
    return undefined;
  }
}

/** The server's limits on a subject. */
const maxId = 2000;
const maxName = 200;

interface Entry {
  /** Kind and the whole id: what makes two declarations the same object. */
  key: string;
  subject: PageSubject;
}

const keyOf = (kind: string, id: string) => `${kind}
${id}`;

/** A name is cut to fit; an id is not (half a query is a different query), so an over-long one marks the object unsendable. */
function entryOf(subject: PageSubject): Entry {
  const tooLong = subject.id.length > maxId;
  return {
    key: keyOf(subject.kind, subject.id),
    subject: { kind: subject.kind, id: tooLong ? subject.id.slice(0, maxName) : subject.id, name: (subject.name || subject.id).slice(0, maxName), range: subject.range, ...(tooLong ? { tooLong } : {}) },
  };
}

// Pages register in mount order; the last one still mounted is what the reader is looking at
// (a detail panel over a list wins over the list).
let registered: (Entry & { token: symbol })[] = [];
let asked: Entry | null = null;
let dismissed = '';
let open = false;
let prompt: DockState['prompt'] = null;
let seq = 0;
let shownKey = '';
let conversation = storedConversation();
let session = 0;
const waiting: TrendPrompt[] = [];
let snapshot: DockState = { session, open, subject: null, prompt, conversation };
const listeners = new Set<() => void>();

function publish() {
  const candidate = asked ?? registered[registered.length - 1] ?? null;
  const entry = candidate && candidate.key !== dismissed ? candidate : null;
  const subject = entry?.subject ?? null;
  const same = snapshot.session === session && snapshot.open === open && snapshot.prompt === prompt && snapshot.conversation === conversation && shownKey === (entry?.key ?? '')
    && snapshot.subject?.name === subject?.name && snapshot.subject?.range?.from === subject?.range?.from && snapshot.subject?.range?.to === subject?.range?.to;
  if (same) return;
  shownKey = entry?.key ?? '';
  snapshot = { session, open, subject, prompt, conversation };
  listeners.forEach(listener => listener());
}

function discardTransfers() {
  waiting.length = 0;
  if (prompt && 'trends' in prompt) prompt = null;
}

function setConversation(id: string | undefined) {
  discardTransfers();
  conversation = id;
  try {
    if (id === undefined) sessionStorage.removeItem(dockStorageKey);
    else sessionStorage.setItem(dockStorageKey, id);
  } catch {
    // Storage off (private mode, blocked): the drawer just starts blank next time.
  }
  publish();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}

/** The drawer's state; for the shell. */
export function useAssistantDock(): DockState {
  return useSyncExternalStore(subscribe, () => snapshot, () => snapshot);
}

// Charts can name the result the reader actually picked. Only unbound charts inherit the page.
// Neither path may pick up the object named by a quick question.
export function capturePageSelection(result?: PageSubject) {
  const entry = result ? entryOf(result) : registered.at(-1);
  const subject = entry && entry.key !== dismissed ? entry.subject : undefined;
  return {
    captured_ms: Date.now(),
    subject: subject && !subject.tooLong ? {
      kind: subject.kind, id: subject.id, name: subject.name, from: subject.range?.from, to: subject.range?.to,
    } : undefined,
  };
}

export const assistantDock = {
  open() {
    open = true;
    publish();
  },
  close() {
    discardTransfers();
    open = false;
    publish();
  },
  toggle() {
    if (open) discardTransfers();
    open = !open;
    publish();
  },
  /** Removes the object from what the next messages carry, until the reader looks at another one. */
  dismissSubject() {
    dismissed = shownKey;
    asked = null;
    publish();
  },
  /** Forgets the object a quick question named; the shell calls it when the reader moves to another page. */
  clearAsked() {
    if (asked === null) return;
    asked = null;
    publish();
  },
  /** Opens a conversation in the drawer (undefined: a blank new one); kept for the tab. */
  setConversation,
  /** Only a committed draft owns a batch. Closing or switching away leaves the page selection intact. */
  finishTrends(request: TrendPrompt, id: string | undefined, accepted: boolean) {
    if (!open || prompt !== request || id !== conversation) return;
    prompt = waiting.shift() ?? null;
    publish();
    if (accepted) request.onAccepted?.();
  },
  /** A conversation was deleted: the drawer lets go of it if it holds it. */
  forgetConversation(id: string) {
    if (conversation === id) setConversation(undefined);
  },
  /** Signing out: the next person starts with a closed drawer and no conversation in it. What pages declare stays theirs to undo. */
  reset() {
    session++;
    open = false;
    registered = [];
    asked = null;
    dismissed = '';
    prompt = null;
    setConversation(undefined);
  },
};

/**
 * Opens the drawer, about `subject` when given (else about what the page declared), with `question`
 * placed in the input for the reader to send or change.
 */
export function askAssistant(options: { subject?: PageSubject; question?: string } = {}) {
  if (options.subject) {
    asked = entryOf(options.subject);
    dismissed = '';
  }
  if (options.question) {
    discardTransfers();
    prompt = { seq: ++seq, text: options.question };
  }
  open = true;
  publish();
}

/** Queue only explicit chart selections, including clicks made while the drawer chunk is loading. */
export function askAboutTrends(items: TrendAttachment[], onAccepted?: () => void) {
  if (!items.length) return;
  const pending = new Map<string, TrendAttachment>();
  for (const item of items) {
    pending.set(item.key, { ...item });
    if (pending.size > maxFollowups) break; // Keep one extra so the composer can signal overflow.
  }
  asked = null;
  const request = { seq: ++seq, trends: [...pending.values()], onAccepted };
  if (prompt && 'trends' in prompt) waiting.push(request);
  else prompt = request;
  open = true;
  publish();
}

/**
 * Declares the object this page (or panel) is showing for as long as it is mounted; pass null while
 * there is none. A new object clears an earlier "remove" and an earlier quick question about another one.
 */
export function usePageSubject(subject: PageSubject | null | undefined) {
  const kind = subject?.kind;
  const id = subject?.id;
  const name = subject?.name;
  const from = subject?.range?.from;
  const to = subject?.range?.to;
  const tokenRef = useRef<symbol | null>(null);
  // Registering and leaving follow the object alone. Its name and time range change while the reader
  // stays on it (a refresh, a poll, another language); that must not look like leaving and coming back.
  useEffect(() => {
    if (kind === undefined || id === undefined || id === '') return;
    const token = Symbol('subject');
    const entry = entryOf({ kind, id, name: '' });
    tokenRef.current = token;
    registered = [...registered, { ...entry, token }];
    if (dismissed !== entry.key) dismissed = '';
    // Another object is in front now: what was asked about before is no longer what the reader sees.
    if (asked && asked.key !== entry.key) asked = null;
    publish();
    return () => {
      tokenRef.current = null;
      registered = registered.filter(item => item.token !== token);
      // Coming back to the object later starts fresh: the "remove" was about this visit.
      if (dismissed === entry.key) dismissed = '';
      publish();
    };
  }, [kind, id]);
  useEffect(() => {
    const token = tokenRef.current;
    if (token === null || kind === undefined || id === undefined) return;
    const next = entryOf({ kind, id, name: name ?? '', range: from && to ? { from, to } : undefined });
    registered = registered.map(item => (item.token === token ? { ...next, token } : item));
    // A quick question about this same object follows the page's window, too.
    if (asked && asked.key === next.key) asked = next;
    publish();
  }, [kind, id, name, from, to]);
}
