import { formatNumber } from '../../../lib/format';

/** Copies text; the async clipboard where the page may use it, the old selection-and-copy otherwise. */
export async function copyText(text: string): Promise<boolean> {
  if (!text) return false;
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Permission refused or no focus: fall through to the old way.
  }
  const area = document.createElement('textarea');
  area.value = text;
  area.setAttribute('readonly', '');
  area.style.position = 'fixed';
  area.style.opacity = '0';
  const active = document.activeElement as HTMLElement | null;
  document.body.append(area);
  area.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch { ok = false; }
  area.remove();
  active?.focus({ preventScroll: true });
  return ok;
}

/** The clipboard's text, or null when the browser does not let the page read it. */
export async function readText(): Promise<string | null> {
  try {
    if (!navigator.clipboard?.readText || !window.isSecureContext) return null;
    return await navigator.clipboard.readText();
  } catch {
    return null;
  }
}

const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];

/** 1024-based, one decimal under 10: "812 B", "4.2 MiB", "120 MiB". */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  let index = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  let value = bytes / 1024 ** index;
  if (value >= 1023.95 && index < units.length - 1) { index += 1; value /= 1024; }
  return `${index === 0 ? formatNumber(value) : formatNumber(value, { maximumFractionDigits: value < 10 ? 1 : 0 })} ${units[index]}`;
}
