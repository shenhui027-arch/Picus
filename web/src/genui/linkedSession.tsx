import { createContext, useContext, useLayoutEffect, useMemo, useSyncExternalStore, type ReactNode } from 'react';
import { emptyLinks, projectLinks, type LinkFigure } from './linkedData';

const none: LinkFigure[] = [];
const inactive = () => none;
const skip = () => () => {};

// Only mounted selections are published. Targets never retain snapshots or draft actions.
export function createLinkSession() {
  const listeners = new Set<() => void>();
  const active = new Map<symbol, LinkFigure>();
  let snapshot = none;
  function publish() {
    snapshot = active.size ? [...active.values()] : none;
    listeners.forEach(listener => listener());
  }
  return {
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    read: () => snapshot,
    mount(figure: LinkFigure) {
      const token = Symbol();
      active.set(token, figure);
      publish();
      return () => { if (active.delete(token)) publish(); };
    },
  };
}

const Session = createContext<ReturnType<typeof createLinkSession> | undefined>(undefined);

/** Share highlights only inside one conversation or one pinned report version. */
export function LinkedSession({ scope, children }: { scope?: string | number; children: ReactNode }) {
  const session = useMemo(() => scope ? createLinkSession() : undefined, [scope]);
  return <Session.Provider value={session}>{children}</Session.Provider>;
}

/** A standalone analysis still needs mount tracking for tabs and collapsed sections. */
export function LinkedReply({ messageId, children }: { messageId?: number; children: ReactNode }) {
  const session = useContext(Session);
  return session ? children : <LinkedSession scope={messageId}>{children}</LinkedSession>;
}

export function useLinkedProjection(figure?: LinkFigure, local: LinkFigure[] = none) {
  const session = useContext(Session);
  const store = figure && session;
  useLayoutEffect(() => {
    if (store && figure?.selected) return store.mount(figure);
  }, [store, figure]);
  const origins = useSyncExternalStore(store?.subscribe ?? skip, store?.read ?? inactive, () => local);
  return useMemo(() => figure && origins.length ? projectLinks(figure, origins) : emptyLinks, [figure, origins]);
}
