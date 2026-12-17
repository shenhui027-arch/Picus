import { createContext, useContext } from 'react';
import type { FollowupSelection } from './followup';
import type { LayoutMode } from './surface';

export const LayoutContext = createContext<ReadonlyMap<string, LayoutMode>>(new Map());

/** What an interface needs from the reply it is in. */
export interface A2uiReply {
  timezone?: string;
  historical?: boolean;
  /** A selection edits the draft, even on historical replies. It never dispatches an action. */
  messageId?: number;
  selection?: FollowupSelection;
  onSelect?: (selection: FollowupSelection | null) => void;
  /** Only the latest reply can send a UI action. */
  onAction?: (content: string) => void;
}

export const A2uiReplyContext = createContext<A2uiReply>({});

export const useA2uiReply = () => useContext(A2uiReplyContext);
