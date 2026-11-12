import type { Tone } from '../../ui';
import type { McpServer } from './api';
import { s } from './strings';

export const transportLabel = { http: s.transportHttp, stdio: s.transportStdio } as const;

/** The status never claims more than was observed: a service that was never connected is "未连接", not connected. */
export function statusOf(server: McpServer): { label: string; tone: Tone } {
  if (!server.enabled) return { label: s.statusDisabled, tone: 'neutral' };
  if (server.status === 'connected') return { label: s.statusConnected, tone: 'ok' };
  if (server.status === 'failed') return { label: s.statusFailed, tone: 'bad' };
  return { label: s.statusUnknown, tone: 'warn' };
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
