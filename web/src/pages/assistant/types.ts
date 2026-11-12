/** The agent's record of one thing it did; mirrors `agent.Step` on the server. */
export interface Step {
  id: number;
  run_id: number;
  seq: number;
  parent_step_id: number | null;
  kind: 'model' | 'tool' | 'delegate' | string;
  /** Tool name, or the display name of the specialist. */
  name: string;
  arguments: unknown;
  /** Model steps: the text of that turn. */
  text: string;
  summary: string;
  /** What the model was given (already cut to the limit). Empty in lists and streams: fetch the step for it. */
  result: string;
  truncated: boolean;
  status: 'running' | 'ok' | 'error' | 'denied' | string;
  error: string;
  ref: string;
  started_at: string;
  duration_ms: number;
}

export type MessageStatus = 'complete' | 'streaming' | 'stopped' | 'failed' | 'limit';

export interface Message {
  id: number;
  role: 'user' | 'assistant';
  content: string;
  status: MessageStatus;
  error: string;
  notice: string;
  model_name: string;
  run_id: number | null;
  created_at: string;
  steps?: Step[];
}

export interface Conversation {
  id: number;
  title: string;
  model_id: number | null;
  updated_at: string;
  created_at: string;
}

/** The events of the stream a sent message answers with. */
export type StreamEvent =
  | { type: 'start'; conversation: Conversation; user_message: Message; assistant_message: Message }
  | { type: 'text'; delta: string; parent_step_id: number | null }
  | { type: 'step_start'; step: Step }
  | { type: 'step_end'; step: Step }
  /** `code` is set when the server can say it in the reader's language; `message` is the fallback. */
  | { type: 'notice'; message: string; code?: string }
  | { type: 'done'; message: Message };
