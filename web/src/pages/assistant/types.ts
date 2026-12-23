import type { FollowupRef, SelectionRef } from '../../genui/selection';
import type { UiPreview } from '../../genui/format';
import type { Thought } from './activity';
import type { ReplyContext } from './stream';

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
  /** The model was given only the tool's one-sentence conclusion (`result`); `full_result` is the detail. */
  concluded?: boolean;
  /** A call of a tool that files approval requests: 'awaiting' when it filed one, 'not_filed' when it failed. */
  approval?: '' | 'awaiting' | 'not_filed';
  /** How many credentials were masked in what the tool returned, before the model read it and before it was stored. */
  redacted?: number;
  /** Original result reference on a reused call, or an explicit observation gap. */
  origin?: string;
  observation?: string;
  /** The whole result: in lists for a concluded step, and when the step is fetched on its own. */
  full_result?: string;
  status: 'running' | 'ok' | 'error' | 'denied' | string;
  error: string;
  ref: string;
  started_at: string;
  duration_ms: number;
  /** Model steps: how the turn ended and what it cost. */
  usage?: StepUsage;
  /** Model steps: how many times the call was sent again after a passing failure or an empty answer. */
  retries?: number;
  /** A model step with stored thinking, fetched on request (the usage may not count its tokens). */
  thought?: boolean;
}

/** A model call about to be sent again; mirrors `agent.Retry` on the server. */
export interface Retry {
  /** 1 for the first retry. */
  attempt: number;
  max: number;
  wait_ms: number;
  /** The failed call had streamed text, now void. */
  discard?: boolean;
  /** The call came back with nothing, rather than failing. */
  empty?: boolean;
}

/** What one model turn cost, as the service reported it; null is not known, which is not 0. */
export interface StepUsage {
  /** 'end' | 'tool_use' | 'max_tokens' | 'content_filter', or another the server names. */
  stop_reason: string | null;
  /** The stop reason as the service wrote it (finish_reason, stop_reason), which stop_reason was mapped from. */
  stop_reason_raw: string | null;
  input_tokens: number | null;
  output_tokens: number | null;
  cache_read_tokens: number | null;
  cache_write_tokens: number | null;
  thinking_tokens: number | null;
  tool_calls?: number | null;
}

export type MessageStatus = 'complete' | 'streaming' | 'stopped' | 'failed' | 'limit';

export interface PageReceiptWarning {
  at: string;
  code: string;
  hint?: string;
}

export interface PageReceipt {
  page_id: number;
  version: number;
  path: string;
  dropped?: string[];
  warnings?: PageReceiptWarning[];
}

export interface Message {
  id: number;
  role: 'user' | 'assistant';
  content: string;
  status: MessageStatus;
  /** The server's own wording, in Chinese; shown when the code beside it is not one this console words. */
  error: string;
  notice: string;
  /** Stable codes of `error` and `notice`; `error_code` starting with "llm." is a model failure, worded as on the models page. */
  error_code?: string;
  error_params?: Record<string, string | number>;
  notice_code?: string;
  model_name: string;
  run_id: number | null;
  created_at: string;
  steps?: Step[];
  /** Published report pages attached to this reply via `publish_page` or conversation conversion. */
  pages?: PageReceipt[];
  context?: ReplyContext;
  selections?: SelectionRef[];
  /** Messages saved before multi-reference follow-ups. */
  selection?: FollowupRef;
  /** Set on a reply that ended by asking the reader (ask_user). */
  question?: Question;
  /** Client only: the thinking streamed with this reply, which the server does not send back. */
  thoughts?: Thought[];
  /** Local to an open stream. Never a step, saved answer or selectable source. */
  uiPreview?: UiPreview;
  /** Client only: publish_page attempted and fell back to plain text without emitting a page. */
  page_fallback?: boolean;
}

/** A question the model asked; its texts come from the model and are shown as plain text. */
export interface Question {
  text: string;
  options: { id: string; label: string }[];
  /** Set when the server fixed the wording: the card words it from params, by template and option id. */
  template?: 'trace';
  params?: Record<string, string | number>;
  status: 'pending' | 'answered' | 'skipped' | 'expired';
  answer?: { option_id: string; label: string; message_id: number; answered_at: string };
}

export interface Conversation {
  id: number;
  title: string;
  model_id: number | null;
  /** 'viewer' for a conversation born in an IM group chat: answers stay read-only here too. */
  role_cap: '' | 'viewer';
  updated_at: string;
  created_at: string;
}

/** The events of the stream a sent message answers with. */
export type StreamEvent =
  | { type: 'start'; conversation: Conversation; user_message: Message; assistant_message: Message }
  | { type: 'text'; delta: string; parent_step_id: number | null }
  /** The model's thinking, streamed apart from the answer; shown while it lasts, not kept. */
  | { type: 'thinking'; delta: string; parent_step_id: number | null }
  | { type: 'step_start'; step: Step }
  | { type: 'ui_preview'; preview: unknown }
  | { type: 'step_end'; step: Step }
  | ({ type: 'page' } & PageReceipt)
  | ({ type: 'notice' } & Notice)
  /** A model call failed for a passing reason and is sent again; `discard` takes back the text it had streamed. */
  | { type: 'retry'; message: string; retry: Retry; parent_step_id: number | null }
  | { type: 'done'; message: Message; usage?: Usage };

/** A passing remark from the server; `code` (such as "assistant.tools_unavailable") is worded under `notices`, `message` is the fallback. */
export interface Notice {
  message: string;
  code?: string;
  params?: Record<string, string | number>;
}

/** Token use of a conversation; mirrors `assistant.usage` on the server. */
export interface Usage {
  /** Summed over the whole conversation. */
  input_tokens: number;
  output_tokens: number;
  /** The size of the context the latest reply ended with. */
  context_tokens: number;
  /** Of the model in use; 0 when not known. */
  context_window: number;
  /** The context split by part, in estimated tokens; null when the provider reported no usage. */
  parts: { system: number; tools: number; history: number; tool_results: number } | null;
  /** The latest reply had to leave older turns out. */
  truncated_history: boolean;
  /** How far older turns were summarized for the model; null when they never were. Its tokens are in the totals too. */
  compaction?: {
    count: number;
    upto_message_id: number;
    at: string;
    summary_tokens: number;
    spent_input_tokens: number;
    spent_output_tokens: number;
    tokens_before: number;
  } | null;
}

/** '' leaves the thinking effort to the model. */
export type Reasoning = '' | 'low' | 'medium' | 'high' | 'xhigh' | 'max';
