import { useCallback, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { toast } from '../../ui';
import { describeError, usePreviewPageRevision, useRevisePageBlocks } from './api';
import {
  buildRevisionPayload,
  initCanvasDraft,
  validateCanvasDraft,
  type CanvasBlockDraft,
  type CanvasDraftState,
  type CanvasEditController,
} from './CanvasEditBar';
import type { PageDetail } from './types';

// Version, source blocks and draft must move together, including after a background refetch.
function startCanvasRevision(base?: PageDetail) {
  const blocks = base?.snapshot.blocks ?? [];
  return { base, blocks, draft: initCanvasDraft(blocks), history: [] as CanvasDraftState[] };
}

export function canvasRevisionPage(current?: PageDetail, base?: PageDetail) {
  if (!current || !base || current.id !== base.id) return current;
  return { ...current, version: base.version, version_path: base.version_path, snapshot: base.snapshot };
}

export function useCanvasEditSession({
  page,
  onCommitted,
}: {
  page?: PageDetail;
  onCommitted: (newVersion: number) => void;
}) {
  const { t } = useTranslation('reports');
  const [session, setSession] = useState(() => startCanvasRevision());
  const { draft, history, base } = session;
  const editing = !!base && base.id === page?.id;
  const editingPage = useMemo(() => canvasRevisionPage(page, base), [page, base]);
  const [draggingKey, setDraggingKey] = useState<string | null>(null);
  const revise = useRevisePageBlocks(page?.id ?? 0);
  const preview = usePreviewPageRevision(page?.id ?? 0);

  const enter = useCallback(() => {
    setSession(startCanvasRevision(page));
    setDraggingKey(null);
  }, [page]);

  const exit = useCallback(() => {
    setSession(startCanvasRevision());
    setDraggingKey(null);
  }, []);

  const commitDraft = useCallback((updater: (prev: CanvasDraftState) => CanvasDraftState) => {
    setSession(prev => {
      const next = updater(prev.draft);
      if (next === prev.draft) return prev;
      return { ...prev, draft: next, history: [...prev.history.slice(-29), prev.draft] };
    });
  }, []);

  const updateBlock = useCallback(
    (key: string, patch: Partial<CanvasBlockDraft>) => {
      commitDraft(prev => {
        const cur = prev.byKey[key];
        if (!cur) return prev;
        return {
          ...prev,
          byKey: { ...prev.byKey, [key]: { ...cur, ...patch } },
        };
      });
    },
    [commitDraft],
  );

  const moveBlock = useCallback(
    (key: string, direction: 'up' | 'down') => {
      commitDraft(prev => {
        const idx = prev.order.indexOf(key);
        const nextIdx = direction === 'up' ? idx - 1 : idx + 1;
        if (idx < 0 || nextIdx < 0 || nextIdx >= prev.order.length) return prev;
        const order = [...prev.order];
        [order[idx], order[nextIdx]] = [order[nextIdx], order[idx]];
        return { ...prev, order };
      });
    },
    [commitDraft],
  );

  const reorderBlocks = useCallback(
    (sourceKey: string, targetKey: string) => {
      if (!sourceKey || !targetKey || sourceKey === targetKey) return;
      commitDraft(prev => {
        const from = prev.order.indexOf(sourceKey);
        const to = prev.order.indexOf(targetKey);
        if (from < 0 || to < 0 || from === to) return prev;
        const order = [...prev.order];
        const [moved] = order.splice(from, 1);
        order.splice(to, 0, moved);
        return { ...prev, order };
      });
    },
    [commitDraft],
  );

  const undo = useCallback(() => {
    setSession(prev => {
      const last = prev.history.at(-1);
      return last ? { ...prev, draft: last, history: prev.history.slice(0, -1) } : prev;
    });
  }, []);

  const reset = useCallback(() => {
    commitDraft(() => initCanvasDraft(session.blocks));
  }, [commitDraft, session.blocks]);

  const { payload, changeCount } = useMemo(
    () => buildRevisionPayload(base?.version ?? 0, session.blocks, draft),
    [base, session.blocks, draft],
  );
  const validation = useMemo(() => validateCanvasDraft(session.blocks, draft), [session.blocks, draft]);
  const validationError = validation.hasErrors ? t('canvasEdit.forbiddenCharsHint') : null;

  const runPreview = useCallback(() => {
    if (changeCount === 0 || validation.hasErrors || preview.isPending) return;
    preview.mutate(payload, {
      onError: err => toast({ title: describeError(err, t('canvasEdit.previewFailed')), tone: 'bad' }),
    });
  }, [changeCount, payload, preview, t, validation.hasErrors]);

  const save = useCallback(() => {
    if (changeCount === 0 || validation.hasErrors || revise.isPending) return;
    revise.mutate(payload, {
      onSuccess: res => {
        toast({ title: t('canvasEdit.savedToast', { version: res.version }), tone: 'ok' });
        exit();
        onCommitted(res.version);
      },
      onError: err => toast({ title: describeError(err, t('canvasEdit.saveFailed')), tone: 'bad' }),
    });
  }, [changeCount, exit, onCommitted, payload, revise, t, validation.hasErrors]);

  const controller: CanvasEditController = useMemo(
    () => ({ draft, validation, saving: revise.isPending, draggingKey, setDraggingKey, updateBlock, moveBlock, reorderBlocks }),
    [draft, validation, revise.isPending, draggingKey, updateBlock, moveBlock, reorderBlocks],
  );

  return {
    editing,
    page: editingPage,
    enter,
    exit,
    controller,
    changeCount,
    validationError,
    canUndo: history.length > 0,
    undo,
    reset,
    previewDiff: preview.variables === payload ? preview.data ?? null : null,
    clearPreview: preview.reset,
    runPreview,
    previewing: preview.isPending,
    save,
    saving: revise.isPending,
  };
}
