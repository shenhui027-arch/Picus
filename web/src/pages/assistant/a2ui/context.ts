import { createContext, useContext } from 'react';

/** What an interface needs from the reply it is in. */
export interface A2uiReply {
  /** Sends what the person did with an interface as their next message; absent while nothing can be sent. */
  timezone?: string;
  historical?: boolean;
  onAction?: (content: string) => void;
}

export const A2uiReplyContext = createContext<A2uiReply>({});

export const useA2uiReply = () => useContext(A2uiReplyContext);
