import { useEffect, useSyncExternalStore } from 'react';

/**
 * The assistant drawer's state, shared between the shell (which draws the drawer) and the pages
 * (which say what they are showing and may open the drawer about it). A page needs nothing from the
 * shell but this module: no provider, and a page that never calls it works as before.
 */

/** The kinds of object a page can declare; the server accepts exactly these. */
export type SubjectKind = 'service' | 'incident' | 'device' | 'topology_node' | 'kube_workload' | 'log_query' | 'metric_query';

/** What the reader is looking at. Sent with a message as data, so the model knows what "this" is. */
export interface PageSubject {
  kind: SubjectKind;
  /** The stable identifier a tool can query with: a service name, an incident id, a device id, "cluster/namespace/kind/name", the query text. */
  id: string;
  /** What the chip above the input shows. */
  name: string;
  /** The time window the page is showing, as ISO timestamps. */
  range?: { from: string; to: string };
}

export interface DockState {
  open: boolean;
  /** The object a message would carry: the one a quick question named, else the page's; null once removed. */
  subject: PageSubject | null;
  /** A question to put in the input (never sent on its own); `seq` changes with every request. */
  prompt: { seq: number; text: string } | null;
}

/** The server's limits on a subject; longer values are cut here rather than refused there. */
const maxId = 2000;
const maxName = 200;

function clip(subject: PageSubject): PageSubject {
  return { ...subject, id: subject.id.slice(0, maxId), name: subject.name.slice(0, maxName) };
}

const keyOf = (subject: PageSubject | null) => (subject ? `${subject.kind}\n${subject.id}` : '');

// Pages register in mount order; the last one still mounted is what the reader is looking at
// (a detail panel over a list wins over the list).
let registered: { token: symbol; subject: PageSubject }[] = [];
let asked: PageSubject | null = null;
let dismissed = '';
let open = false;
let prompt: DockState['prompt'] = null;
let seq = 0;
let snapshot: DockState = { open, subject: null, prompt };
const listeners = new Set<() => void>();

function publish() {
  const candidate = asked ?? registered[registered.length - 1]?.subject ?? null;
  const subject = candidate && keyOf(candidate) !== dismissed ? candidate : null;
  const same = snapshot.open === open && snapshot.prompt === prompt && keyOf(snapshot.subject) === keyOf(subject) && snapshot.subject?.name === subject?.name
    && snapshot.subject?.range?.from === subject?.range?.from && snapshot.subject?.range?.to === subject?.range?.to;
  if (same) return;
  snapshot = { open, subject, prompt };
  listeners.forEach(listener => listener());
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}

/** The drawer's state; for the shell. */
export function useAssistantDock(): DockState {
  return useSyncExternalStore(subscribe, () => snapshot);
}

export const assistantDock = {
  open() {
    open = true;
    publish();
  },
  close() {
    open = false;
    publish();
  },
  toggle() {
    open = !open;
    publish();
  },
  /** Removes the object from what the next messages carry, until the reader looks at another one. */
  dismissSubject() {
    dismissed = keyOf(snapshot.subject);
    asked = null;
    publish();
  },
  /** Forgets the object a quick question named; the shell calls it when the reader moves to another page. */
  clearAsked() {
    if (asked === null) return;
    asked = null;
    publish();
  },
};

/**
 * Opens the drawer, about `subject` when given (else about what the page declared), with `question`
 * placed in the input for the reader to send or change.
 */
export function askAssistant(options: { subject?: PageSubject; question?: string } = {}) {
  if (options.subject) {
    asked = clip(options.subject);
    dismissed = '';
  }
  if (options.question) prompt = { seq: ++seq, text: options.question };
  open = true;
  publish();
}

/**
 * Declares the object this page (or panel) is showing for as long as it is mounted; pass null while
 * there is none. A new object clears an earlier "remove".
 */
export function usePageSubject(subject: PageSubject | null | undefined) {
  const kind = subject?.kind;
  const id = subject?.id;
  const name = subject?.name;
  const from = subject?.range?.from;
  const to = subject?.range?.to;
  useEffect(() => {
    if (kind === undefined || id === undefined || id === '') return;
    const entry = { token: Symbol('subject'), subject: clip({ kind, id, name: name || id, range: from && to ? { from, to } : undefined }) };
    registered = [...registered, entry];
    if (dismissed !== keyOf(entry.subject)) dismissed = '';
    publish();
    return () => {
      registered = registered.filter(item => item.token !== entry.token);
      // Coming back to the object later starts fresh: the "remove" was about this visit.
      if (dismissed === keyOf(entry.subject)) dismissed = '';
      publish();
    };
  }, [kind, id, name, from, to]);
}
