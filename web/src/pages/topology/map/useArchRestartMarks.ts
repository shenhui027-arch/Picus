import { useContext, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { compactRestartCount, NodeMarks, nodeMark, type MarkData } from '../../restarts/RestartMark';
import type { MapComponent } from './api';
import type { ArchRestart } from './ArchGlyphs';
import type { ArchBandItem } from './archModel';

/** The SVG and its hover panel share each component or host group's aggregated restart mark. */
export function useArchRestartMarks(
  components: MapComponent[],
  hostByKey: ReadonlyMap<string, ArchBandItem>,
  showStatus: boolean,
) {
  const nodeMarks = useContext(NodeMarks);
  const { t, ready } = useTranslation('restarts', { useSuspense: false });
  return useMemo(() => {
    const marks = new Map<string, MarkData & ArchRestart>();
    if (!showStatus || !nodeMarks.size || !ready) return marks;
    const add = (key: string, ids: number[]) => {
      const mark = nodeMark(nodeMarks, ids);
      if (mark) marks.set(key, {
        ...mark,
        countText: compactRestartCount(mark.count),
        label: t('mark.label', { count: mark.count }),
      });
    };
    for (const comp of components) add(comp.key, comp.node_ids);
    for (const [key, host] of hostByKey) add(key, host.hostIds ?? []);
    return marks;
  }, [showStatus, nodeMarks, components, hostByKey, ready, t]);
}
