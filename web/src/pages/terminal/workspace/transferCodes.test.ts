import { describe, expect, it } from 'vitest';

// Every error code the server's file transfers answer with (server/internal/terminal/files.go,
// transferStatus and the checks before it), as errors:<code>. A code is looked up by a template, so
// nothing else stops its text from being taken for unused.
const codes = [
  'terminal.transfer_permission_denied', 'terminal.transfer_disabled', 'terminal.transfer_not_approved', 'terminal.transfer_limit_reached',
  'terminal.transfer_not_found', 'terminal.transfer_exists', 'terminal.transfer_scope_changed', 'terminal.window_not_active',
  'terminal.transfer_too_large', 'terminal.transfer_window_quota', 'terminal.transfer_invalid_path', 'terminal.transfer_not_regular',
  'terminal.transfer_invalid_request', 'terminal.transfer_too_many', 'terminal.transfer_no_space', 'terminal.transfer_cancelled',
  'terminal.transfer_request_not_sent_cancelled', 'terminal.transfer_request_not_sent_timeout', 'terminal.server_stopped',
  'terminal.transfer_size_mismatch', 'terminal.transfer_io_error', 'terminal.transfer_protocol', 'terminal.transfer_unsupported_platform',
  'terminal.transfer_corrupt', 'terminal.transfer_uncertain', 'terminal.transfer_device_offline', 'terminal.transfer_edge_disconnected',
  'terminal.transfer_no_answer', 'terminal.transfer_edge_error', 'terminal.transfer_edge_outdated', 'terminal.transfer_server_outdated',
  'terminal.transfer_path_parent', 'terminal.transfer_length_required', 'terminal.transfer_not_enabled',
];

const files = import.meta.glob<Record<string, Record<string, unknown>>>('../../../locales/*/errors.json', { eager: true, import: 'default' });

describe('file transfer error codes', () => {
  it('are checked in zh-CN, en and zh-TW', () => {
    expect(Object.keys(files).map(path => path.split('/').at(-2)).sort()).toEqual(['en', 'zh-CN', 'zh-TW']);
  });

  for (const [path, errors] of Object.entries(files)) {
    it(`have a text in ${path.split('/').at(-2)}`, () => {
      expect(codes.filter(code => typeof errors.terminal?.[code.slice('terminal.'.length)] !== 'string')).toEqual([]);
    });
  }
});
