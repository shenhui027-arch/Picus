/** Helpers for terminal paste confirmation, sanitization and high-risk command detection. */

const dangerRules: { label: string; pattern: RegExp }[] = [
  {
    label: 'rm -rf',
    pattern: /\brm\s+(?:-[a-zA-Z]*r[a-zA-Z]*f[a-zA-Z]*|-[a-zA-Z]*f[a-zA-Z]*r[a-zA-Z]*|-[a-zA-Z]*r\b[^;\r\n|&]*\s+-[a-zA-Z]*f\b|-[a-zA-Z]*f\b[^;\r\n|&]*\s+-[a-zA-Z]*r\b)/,
  },
  { label: 'mkfs', pattern: /\bmkfs(?:\.[a-z0-9_+-]+)?\b/ },
  { label: 'dd if=', pattern: /\bdd\b[^;\r\n|&]*\bif=/ },
  { label: 'shutdown', pattern: /\bshutdown\b/ },
  { label: 'reboot', pattern: /\breboot\b/ },
  { label: 'halt', pattern: /\bhalt\b/ },
  { label: 'kubectl delete', pattern: /\bkubectl\s+delete\b/ },
  { label: 'DROP', pattern: /\bDROP\s+/i },
  { label: 'TRUNCATE', pattern: /\bTRUNCATE\s+/i },
  { label: '> /dev/sd', pattern: />\s*\/dev\/sd[a-z0-9]*/ },
];

export function hasLineBreak(text: string): boolean {
  return /[\r\n]/.test(text);
}

export function hasTrailingLineBreak(text: string): boolean {
  return /[\r\n]$/.test(text);
}

/** Confirms whenever paste confirmation is enabled and the text contains any `\r` or `\n` (including a trailing newline on one line). */
export function shouldConfirmPaste(text: string, confirmEnabled: boolean): boolean {
  return confirmEnabled && hasLineBreak(text);
}

export function stripTrailingLineBreaks(text: string): string {
  return text.replace(/[\r\n]+$/, '');
}

/** Strips trailing line breaks and flattens internal breaks to spaces so nothing executes on paste. */
export function sanitizeNoExecute(text: string): string {
  return stripTrailingLineBreaks(text).replace(/\r\n|[\r\n]/g, ' ');
}

export function pasteLineCount(text: string): number {
  if (!text) return 0;
  const trimmed = text.replace(/(?:\r\n|\r|\n)$/, '');
  return trimmed ? trimmed.split(/\r\n|\r|\n/).length : 1;
}

export function matchDangerousPatterns(text: string): string[] {
  const matched: string[] = [];
  for (const rule of dangerRules) {
    if (rule.pattern.test(text)) matched.push(rule.label);
  }
  return matched;
}
