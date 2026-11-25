import type { ArchLayout } from './archModel';

/** Export panel choices (§5.5 导出). */
export interface ArchExportOptions {
  format: 'svg' | 'png' | 'drawio';
  theme: 'light' | 'dark';
  ratio: '16:9' | '4:3' | 'content';
  showStatus: boolean;
  expandMembers: boolean;
  showProtocols: boolean;
  /** Title, scope ("全部" or a system), data time and source line printed on the picture. */
  title: string;
  scope: string;
  dataTime: string;
  source: string;
}

/**
 * Serialises the same ArchSvg markup the screen draws, with light or dark tokens inlined:
 * text stays text, styles inline, no external references (fonts, images, CSS).
 */
export function archToSvg(arch: ArchLayout, options: ArchExportOptions): string {
  void arch;
  void options;
  throw new Error('TODO(agy)');
}

/** Rasterises archToSvg: padded to the ratio and centred, long edge ≥ 3200 px. */
export async function archToPng(arch: ArchLayout, options: ArchExportOptions): Promise<Blob> {
  void arch;
  void options;
  throw new Error('TODO(agy)');
}

/**
 * diagrams.net XML (mxGraphModel): system boxes and tier bands are native containers (parent ids),
 * blocks are vertices inside them, links are edges bound to source and target with the §4.4 line
 * styles and arrows, so a box can be dragged and its lines follow.
 */
export function archToDrawio(arch: ArchLayout, options: ArchExportOptions): string {
  void arch;
  void options;
  throw new Error('TODO(agy)');
}

/** Above 60 components: one page per system plus a system-level overview (§5.5). */
export function archExportPages(arch: ArchLayout): { title: string; arch: ArchLayout }[] {
  void arch;
  throw new Error('TODO(agy)');
}
