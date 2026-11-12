import type { Tone } from '../../ui';
import type { McpServer } from './api';

/** The status never claims more than was observed: a service that was never connected is "not connected", not connected. `key` is under `status.` in the mcp translations. */
export function statusOf(server: McpServer): { key: 'disabled' | 'connected' | 'failed' | 'unknown'; tone: Tone } {
  if (!server.enabled) return { key: 'disabled', tone: 'neutral' };
  if (server.status === 'connected') return { key: 'connected', tone: 'ok' };
  if (server.status === 'failed') return { key: 'failed', tone: 'bad' };
  return { key: 'unknown', tone: 'warn' };
}

/** The URL of an HTTP service, or the command line of a local process. */
export const addressOf = (server: McpServer) => (server.transport === 'http' ? server.url : [server.command, ...server.args].join(' '));

/** What every admin action on a server needs: the mutations and the dialogs they open. */
export interface ServerActions {
  test: (server: McpServer) => void;
  testing: (server: McpServer) => boolean;
  edit: (server: McpServer) => void;
  remove: (server: McpServer) => void;
}
