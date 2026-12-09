import { createContext, useContext } from 'react';

/** What an interface block needs from the reply it is in. */
export interface A2uiReply {
  /** The reply is still being written: a block that has not arrived yet shows a placeholder. */
  live: boolean;
  /** Sends what the person did with a block as their next message; absent while nothing can be sent. */
  onAction?: (content: string) => void;
}

export const A2uiReplyContext = createContext<A2uiReply>({ live: false });

export const useA2uiReply = () => useContext(A2uiReplyContext);
