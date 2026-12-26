import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { useIsAdmin } from '../../lib/session';
import { toast } from '../../ui';
import { describeError, useCreateCustomTemplate, useUpdateCustomTemplate } from './api';
import { usePageLabels } from './labels';
import {
  buildLayoutSpecFromDraft,
  createBlankStudioDraft,
  draftFromCustomTemplate,
  validateStudioDraft,
  type StudioDraft,
} from './templateStudioPalette';
import type { CustomTemplate, PageTemplate } from './types';

export interface TemplateStudioDraftOptions {
  open: boolean;
  /** Pass null to start a blank template, or the saved version the user opened. */
  template: CustomTemplate | null;
  presets: PageTemplate[];
  onClose: () => void;
  onSaved?: (saved: CustomTemplate) => void;
}

export function studioCloseAction(initial: StudioDraft, draft: StudioDraft, sectionTitle: string, saving: boolean) {
  if (saving) return 'ignore';
  return sectionTitle || JSON.stringify(initial) !== JSON.stringify(draft) ? 'confirm' : 'close';
}

export function useTemplateStudioDraft(
  { open, template, presets, onClose, onSaved }: TemplateStudioDraftOptions,
  onReset: () => void,
) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const isAdmin = useIsAdmin();
  const createTemplate = useCreateCustomTemplate();
  const updateTemplate = useUpdateCustomTemplate();

  const buildVersion = (source: CustomTemplate | null) => ({
    template: source,
    draft: source
      ? draftFromCustomTemplate(source, presets, (sec, idx) =>
          sec.title_key ? resolveLabel(sec.title_key) : t('studio.defaultSectionTitle', { number: idx + 1 }),
        )
      : createBlankStudioDraft({
          callout: t('blocks.defaultTitle.callout'),
          stats: t('blocks.defaultTitle.stats'),
          trend: t('studio.palette.timeSeries'),
        }),
  });

  const [base, setBase] = useState(() => buildVersion(template));
  const [localDraft, setDraft] = useState(base.draft);
  const [latest, setLatest] = useState<typeof base | null>(null);
  const [viewingLatest, setViewingLatest] = useState(false);
  const draft = viewingLatest && latest ? latest.draft : localDraft;
  const [discard, setDiscard] = useState<'close' | 'reload' | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [newSectionTitle, setNewSectionTitle] = useState('');

  const loadVersion = (version: typeof base) => {
    setBase(version);
    setDraft(version.draft);
    setLatest(null);
    setViewingLatest(false);
    setDiscard(null);
    setErrorMsg(null);
    setNewSectionTitle('');
    onReset();
  };

  useEffect(() => {
    if (!open) return;
    // Bind the draft and its version together. A background refetch must not rebase an open editor.
    loadVersion(buildVersion(template));
  }, [open, template?.id]);

  const saving = createTemplate.isPending || updateTemplate.isPending;
  const submitting = useRef(false);

  const requestClose = () => {
    if (discard) return;
    const action = studioCloseAction(base.draft, localDraft, newSectionTitle, saving || submitting.current);
    if (action === 'confirm') setDiscard('close');
    if (action === 'close') onClose();
  };

  const handleSave = async () => {
    if (saving || submitting.current || latest) return;
    const validationKey = validateStudioDraft(draft);
    if (validationKey) {
      setErrorMsg(t(validationKey));
      return;
    }
    setErrorMsg(null);
    const layout_spec = buildLayoutSpecFromDraft(draft);
    const common = {
      name: draft.name.trim(),
      description: draft.description.trim(),
      category: draft.category,
      scope: isAdmin ? draft.scope : ('personal' as const),
      theme: draft.theme,
      layout_spec,
      ...(Object.keys(draft.bindings).length > 0 ? { bindings: draft.bindings } : {}),
    };

    submitting.current = true;
    try {
      const saved = base.template
        ? await updateTemplate.mutateAsync({ id: base.template.id, expected_updated_at: base.template.updated_at, ...common })
        : await createTemplate.mutateAsync({
            ...common,
            ...(draft.baseTemplateKey ? { base_template_key: draft.baseTemplateKey } : {}),
          });
      toast({ title: t(base.template ? 'studio.savedToast' : 'studio.createdToast', { name: saved.name }), tone: 'ok' });
      onSaved?.(saved);
      onClose();
    } catch (error) {
      if (error instanceof ApiError && error.code === 'pages.template_conflict') {
        const current = error.details?.latest as CustomTemplate | undefined;
        if (current && current.id === base.template?.id) {
          setLatest(buildVersion(current));
          return;
        }
      }
      setErrorMsg(describeError(error, t('studio.saveFailed')));
    } finally {
      submitting.current = false;
    }
  };

  const confirmDiscard = () => {
    if (discard === 'reload' && latest) loadVersion(latest);
    else if (discard === 'close') {
      setDiscard(null);
      onClose();
    }
  };

  return {
    draft, setDraft, isAdmin,
    newSectionTitle, setNewSectionTitle,
    errorMsg, setErrorMsg,
    saving, handleSave, requestClose,
    readOnly: saving || viewingLatest,
    hasConflict: latest !== null,
    viewingLatest,
    returnToDraft: () => setViewingLatest(false),
    reviewLatest: () => viewingLatest ? setDiscard('reload') : setViewingLatest(true),
    discard, confirmDiscard,
    cancelDiscard: () => setDiscard(null),
  };
}
