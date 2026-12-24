import { createContext, useContext, useLayoutEffect, useState } from 'react';
import type { FollowupRef, FollowupSelection } from './followup';
import type { LayoutMode } from './surface';
import type { Reading } from './reading';

export const HasDetailTable = createContext(false);

export const LayoutContext = createContext<{
  modes: ReadonlyMap<string, LayoutMode>;
  lanes: ReadonlyMap<string, LayoutMode[]>;
  readings: ReadonlyMap<string, Reading>;
}>({ modes: new Map(), lanes: new Map(), readings: new Map() });

/** What an interface needs from the reply it is in. */
export interface A2uiReply {
  timezone?: string;
  /** Stable even while a streamed reply is not yet selectable. */
  viewId?: number;
  /** This view witnessed the reply being generated, even if an adapter loaded later. */
  streamed?: boolean;
  historical?: boolean;
  /** A selection edits the draft, even on historical replies. It never dispatches an action. */
  messageId?: number;
  selections?: FollowupSelection[];
  onSelect?: (selection: FollowupSelection | null, replace?: FollowupRef | FollowupRef[]) => void;
  /** Only the latest reply can send a UI action. */
  onAction?: (content: string) => void;
  /** Navigates directly to a governed in-app console route for typed ActionBar intents. */
  onNavigate?: (path: string) => void;
}

export const A2uiReplyContext = createContext<A2uiReply>({});

export const useA2uiReply = () => useContext(A2uiReplyContext);

/** Only local display preferences survive a new processor. Never store evidence or draft references here. */
export type PanelViews = Map<string, Map<string, unknown>>;
export const PanelViewContext = createContext<PanelViews | undefined>(undefined);

export function usePanelState<T>(componentId: string, field: string, initial: T) {
  const views = useContext(PanelViewContext);
  const view = views?.get(componentId);
  const state = useState<T>(() => view?.has(field) ? view.get(field) as T : initial);
  const [value] = state;
  useLayoutEffect(() => { view?.set(field, value); }, [view, field, value]);
  return state;
}
