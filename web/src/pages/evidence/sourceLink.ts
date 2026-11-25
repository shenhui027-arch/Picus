/**
 * Where a cited observation can be checked again in the console: the explore pages take the same
 * query and window as URL parameters (pages/telemetry/links.ts). Pure; no network.
 */

/** One tool call as the evidence UI sees it: the step's name and arguments, and when it ran. */
export interface CitedCall {
  tool: string;
  args: unknown;
  /** When the call ran (RFC 3339); the window falls back to 15 minutes before it when args carry none. */
  at: string;
}

export interface SourceLink {
  /** A console path, always starting with "/". */
  href: string;
  /** i18n key under evidence.source.*: metrics, logs, traces, device, knowledge. */
  labelKey: 'metrics' | 'logs' | 'traces' | 'device' | 'knowledge';
}

/**
 * Maps a call to the console page that shows the same data:
 *   query_promql, get_metric_series      -> /explore?tab=metrics&query=<expr>&from=&to=
 *   query_logql, log_samples, log_overview -> /explore?tab=logs&q=<query>&from=&to=
 *   get_trace                            -> /explore?tab=traces&trace=<id>
 *   query_traces                         -> /explore?tab=traces&service=&from=&to=
 *   any call whose args name a device id -> /devices/<id>
 *   knowledge search / document reads    -> the knowledge page of that document
 * Unknown tools or missing arguments: null (the drawer then shows no link).
 */
export function sourceLinkFor(call: CitedCall): SourceLink | null {
  void call;
  return null; // TODO(agy)
}

/**
 * Lines of a raw result that support the cited sentence: lines containing any number (2+ digits or
 * with a decimal point) or quoted token of the sentence. Used to highlight, never to filter.
 */
export function supportingLines(result: string, citedText: string): Set<number> {
  void result;
  void citedText;
  return new Set(); // TODO(agy)
}
