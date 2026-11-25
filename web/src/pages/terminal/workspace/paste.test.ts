import { describe, expect, it } from 'vitest';
import {
  hasLineBreak,
  hasTrailingLineBreak,
  matchDangerousPatterns,
  pasteLineCount,
  sanitizeNoExecute,
  shouldConfirmPaste,
  stripTrailingLineBreaks,
} from './paste';

describe('paste safety', () => {
  it('requires confirmation whenever text contains \\r or \\n, including single-line trailing breaks', () => {
    expect(shouldConfirmPaste('ls -la', true)).toBe(false);
    expect(shouldConfirmPaste('', true)).toBe(false);
    expect(shouldConfirmPaste('reboot\n', true)).toBe(true);
    expect(shouldConfirmPaste('reboot\r\n', true)).toBe(true);
    expect(shouldConfirmPaste('reboot\r', true)).toBe(true);
    expect(shouldConfirmPaste('echo 1\necho 2', true)).toBe(true);
    expect(shouldConfirmPaste('reboot\n', false)).toBe(false);
  });

  it('detects line breaks and trailing line breaks accurately', () => {
    expect(hasLineBreak('abc')).toBe(false);
    expect(hasLineBreak('abc\r')).toBe(true);
    expect(hasLineBreak('abc\n')).toBe(true);
    expect(hasTrailingLineBreak('abc\n')).toBe(true);
    expect(hasTrailingLineBreak('abc\r')).toBe(true);
    expect(hasTrailingLineBreak('a\nb')).toBe(false);
  });

  it('strips only trailing line breaks and preserves internal breaks', () => {
    expect(stripTrailingLineBreaks('ls -la\n')).toBe('ls -la');
    expect(stripTrailingLineBreaks('ls -la\r\n\n')).toBe('ls -la');
    expect(stripTrailingLineBreaks('ls -la\r')).toBe('ls -la');
    expect(stripTrailingLineBreaks('echo 1\necho 2\n')).toBe('echo 1\necho 2');
  });

  it('sanitizes text for insert-without-running with zero CR or LF remaining', () => {
    expect(sanitizeNoExecute('systemctl status nginx\n')).toBe('systemctl status nginx');
    const flat = sanitizeNoExecute('cd /tmp\r\nls -la\n');
    expect(flat).toBe('cd /tmp ls -la');
    expect(/[\r\n]/.test(flat)).toBe(false);
  });

  it('counts lines cleanly', () => {
    expect(pasteLineCount('')).toBe(0);
    expect(pasteLineCount('\n')).toBe(1);
    expect(pasteLineCount('reboot\n')).toBe(1);
    expect(pasteLineCount('a\nb\n')).toBe(2);
    expect(pasteLineCount('a\r\nb\r\nc')).toBe(3);
  });

  it('matches all high-risk command patterns without duplicates', () => {
    expect(matchDangerousPatterns('rm -rf /tmp/a')).toEqual(['rm -rf']);
    expect(matchDangerousPatterns('rm -fr /')).toEqual(['rm -rf']);
    expect(matchDangerousPatterns('rm -r -f /a')).toEqual(['rm -rf']);
    expect(matchDangerousPatterns('mkfs.ext4 /dev/sdb')).toEqual(['mkfs']);
    expect(matchDangerousPatterns('dd if=/dev/zero of=/dev/sda')).toEqual(['dd if=']);
    expect(matchDangerousPatterns('shutdown -h now')).toEqual(['shutdown']);
    expect(matchDangerousPatterns('reboot\n')).toEqual(['reboot']);
    expect(matchDangerousPatterns('halt')).toEqual(['halt']);
    expect(matchDangerousPatterns('kubectl delete pod nginx')).toEqual(['kubectl delete']);
    expect(matchDangerousPatterns('DROP TABLE users;')).toEqual(['DROP']);
    expect(matchDangerousPatterns('drop database app;')).toEqual(['DROP']);
    expect(matchDangerousPatterns('TRUNCATE TABLE logs;')).toEqual(['TRUNCATE']);
    expect(matchDangerousPatterns('cat x > /dev/sda')).toEqual(['> /dev/sd']);
    expect(matchDangerousPatterns('echo 1 >/dev/sdb1')).toEqual(['> /dev/sd']);

    expect(matchDangerousPatterns('rm -rf /a\nrm -rf /b\nreboot\n')).toEqual(['rm -rf', 'reboot']);
    expect(matchDangerousPatterns('ls -la\nrm file.txt\nkubectl get pods\necho backdrop\n')).toEqual([]);
  });
});
