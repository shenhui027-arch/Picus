import { describe, expect, it } from 'vitest';
import type { ChangeView } from './api';
import {
  canApproveActionRequest,
  extractChangePrecheck,
  formatChangeSourceParts,
} from './changeApproval';

describe('change run approval rules', () => {
  it('blocks self-approval for change_run requests even if can_decide is true', () => {
    expect(
      canApproveActionRequest(
        { source: 'change_run', can_decide: true, requested_by: 'alice' },
        'alice',
      ),
    ).toBe(false);

    expect(
      canApproveActionRequest(
        { source: 'change_run', can_decide: true, requested_by: 'alice' },
        'bob',
      ),
    ).toBe(true);

    expect(
      canApproveActionRequest(
        { source: 'change_run', can_decide: false, requested_by: 'alice' },
        'bob',
      ),
    ).toBe(false);

    // Non-change-run requests still follow server can_decide.
    expect(
      canApproveActionRequest(
        { source: 'manual', can_decide: true, requested_by: 'alice' },
        'alice',
      ),
    ).toBe(true);
  });

  it('extracts package artifact, scriptlets, transaction, baseline and config_edits', () => {
    const view: ChangeView = {
      run_id: 9,
      step_id: 31,
      skill_name: 'nginx-upgrade',
      revision: 1,
      content_digest: 'sha256:1234',
      role: 'canary',
      seq: 2,
      direction: 'forward',
      attempt: 1,
      from_version: '1.26.2',
      to_version: '1.26.3',
      classes: ['root', 'package'],
      precheck: {
        artifact: {
          file: 'nginx-1.26.3-1.el9.rpm',
          sha256: 'deadbeef',
          scriptlets: ['preinstall', 'postinstall'],
          transaction: ['upgrade nginx 1.26.2 -> 1.26.3'],
        },
        config: {
          '/etc/nginx/nginx.conf': 'cafebabe',
        },
        config_edits: {
          worker_connections: '2048',
        },
      },
      rollback: 'package.switch_version 1.26.3 -> 1.26.2',
    };

    const parsed = extractChangePrecheck(view, { file: 'nginx.conf' });
    expect(parsed.artifact).toEqual({
      sha256: 'deadbeef',
      file: 'nginx-1.26.3-1.el9.rpm',
    });
    expect(parsed.scriptlets).toEqual(['preinstall', 'postinstall']);
    expect(parsed.transaction).toEqual(['upgrade nginx 1.26.2 -> 1.26.3']);
    expect(parsed.baseline).toEqual([{ path: '/etc/nginx/nginx.conf', sha256: 'cafebabe' }]);
    expect(parsed.configEdits).toEqual([
      { file: 'nginx.conf', field: 'worker_connections', value: '2048' },
    ]);
  });

  it('falls back to config.apply params when precheck lacks config_edits', () => {
    const parsed = extractChangePrecheck(
      {
        run_id: 10,
        skill_name: 'redis-tune',
        revision: 1,
        content_digest: 'sha256:abcd',
        from_version: '7.0',
        to_version: '7.0',
      },
      {
        root: '/etc/redis',
        file: 'redis.conf',
        baseline: 'base123',
        fields: '{"maxmemory":"256mb","appendonly":"yes"}',
      },
    );

    expect(parsed.baseline).toEqual([{ path: 'redis.conf', sha256: 'base123' }]);
    expect(parsed.configEdits).toEqual([
      { file: 'redis.conf', field: 'appendonly', value: 'yes' },
      { file: 'redis.conf', field: 'maxmemory', value: '256mb' },
    ]);
    expect(parsed.scriptlets).toBeNull();
  });

  it('formats change source metadata parts', () => {
    expect(
      formatChangeSourceParts({
        run_id: 15,
        skill_name: 'kafka-upgrade',
        revision: 3,
        content_digest: 'sha256:999',
        role: 'canary',
        seq: 4,
        from_version: '3.7.0',
        to_version: '3.8.0',
      }),
    ).toEqual({ runId: 15, role: 'canary', seq: 4 });
  });
});
