import { strToU8, zipSync } from 'fflate';

// The write-only subset used by the pinned PptxGenJS ES module for a
// presentation and its embedded spreadsheets. Never unpack user archives.
export default class PptxZip {
  private readonly entries: Record<string, Uint8Array> = Object.create(null);

  folder() { return this; } // All file calls use paths from the archive root.

  file(path: string, input: string, opts?: { base64?: boolean }) {
    if (typeof input !== 'string') throw new TypeError('Unsupported PPTX part');
    this.entries[path] = opts?.base64 ? Uint8Array.from(atob(input), c => c.charCodeAt(0)) : strToU8(input);
    return this;
  }

  async generateAsync({ type }: { type: string }) {
    const bytes = zipSync(this.entries, { level: 4 });
    if (type === 'base64') {
      let data = '';
      for (let i = 0; i < bytes.length; i += 8192) data += String.fromCharCode(...bytes.subarray(i, i + 8192));
      return btoa(data);
    }
    if (type === 'blob') return new Blob([new Uint8Array(bytes)], {
      type: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
    });
    throw new TypeError('Unsupported PPTX output');
  }
}
