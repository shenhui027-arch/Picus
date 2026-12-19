export { formatBytes } from '../../../lib/format';

/** The clipboard's text, or null when the browser does not let the page read it. */
export async function readText(): Promise<string | null> {
  try {
    if (!navigator.clipboard?.readText || !window.isSecureContext) return null;
    return await navigator.clipboard.readText();
  } catch {
    return null;
  }
}
