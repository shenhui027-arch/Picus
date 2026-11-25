/** Copies text or an image, returning false when the browser refuses the copy. */
export async function copyToClipboard(content: string | Blob): Promise<boolean> {
  if (content === '') return false;
  try {
    if (typeof window !== 'undefined' && window.isSecureContext) {
      if (typeof content === 'string' && navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(content);
        return true;
      }
      if (typeof content !== 'string' && navigator.clipboard?.write && typeof ClipboardItem !== 'undefined') {
        await navigator.clipboard.write([new ClipboardItem({ [content.type]: content })]);
        return true;
      }
    }
  } catch {
    // Try selection-based copying for text when the async clipboard is denied.
  }

  if (typeof content !== 'string' || typeof document === 'undefined') return false;
  const area = document.createElement('textarea');
  area.value = content;
  area.readOnly = true;
  area.style.position = 'fixed';
  area.style.opacity = '0';
  const active = document.activeElement as HTMLElement | null;
  // Modal focus traps require the selection to stay inside the dialog.
  const parent = active?.closest('[role="dialog"], [role="alertdialog"]') ?? document.body;
  parent.append(area);
  try {
    area.select();
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    area.remove();
    active?.focus({ preventScroll: true });
  }
}
