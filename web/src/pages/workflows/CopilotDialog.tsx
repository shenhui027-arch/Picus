import { AlertCircle, CheckCircle2, Sparkles, Wand2 } from 'lucide-react';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Dialog, DialogContent, DialogFooter, Spinner, Switch, Textarea } from '../../ui';
import { useWorkflowCopilot, type Catalog, type CopilotResponse, type Definition } from './api';
import { triggerIcons, TypeMark, useIssueText, useStepSummary, useTriggerSummary } from './parts';

const EXAMPLE_KEYS = ['dailyBrief', 'incidentTriage', 'serviceHealthCheck'] as const;

interface CopilotDialogProps {
  open: boolean;
  /** Current draft definition when opened inside the Editor; enables "refine current workflow" mode. */
  currentDefinition?: Definition;
  catalog?: Catalog;
  onApply: (draft: CopilotResponse) => void;
  onClose: () => void;
}

/**
 * AI Workflow Copilot dialog: generates or refines a candidate workflow draft from natural language.
 * Applying pushes the previous graph onto the editor's Undo stack and NEVER auto-saves or auto-enables.
 */
export function CopilotDialog({ open, currentDefinition, catalog, onApply, onClose }: CopilotDialogProps) {
  const { t, i18n } = useTranslation('workflows');
  const copilot = useWorkflowCopilot();
  const triggerSummary = useTriggerSummary();
  const stepSummary = useStepSummary(catalog);
  const issueText = useIssueText();

  const hasCurrentSteps = Boolean(currentDefinition && currentDefinition.steps.length > 0);
  const [prompt, setPrompt] = useState('');
  const [refineCurrent, setRefineCurrent] = useState(hasCurrentSteps);
  const [candidate, setCandidate] = useState<CopilotResponse | null>(null);

  const prevOpenRef = useRef(open);
  useEffect(() => {
    if (open && !prevOpenRef.current) {
      setRefineCurrent(hasCurrentSteps);
    }
    prevOpenRef.current = open;
  }, [open, hasCurrentSteps]);

  const generate = (event?: FormEvent) => {
    event?.preventDefault();
    const trimmed = prompt.trim();
    if (!trimmed || copilot.isPending) return;
    copilot.mutate(
      {
        prompt: trimmed,
        current_definition: hasCurrentSteps && refineCurrent ? currentDefinition : undefined,
        language: i18n.language,
      },
      {
        onSuccess: result => setCandidate(result),
      },
    );
  };

  const handleClose = () => {
    copilot.reset();
    onClose();
  };

  const applyCandidate = () => {
    if (!candidate) return;
    onApply(candidate);
    setCandidate(null);
    setPrompt('');
    copilot.reset();
    onClose();
  };

  const TriggerIcon = candidate ? triggerIcons[candidate.definition.trigger.type] : null;

  return (
    <Dialog open={open} onOpenChange={next => { if (!next) handleClose(); }}>
      <DialogContent
        size="lg"
        align="top"
        title={
          <span className="inline-flex items-center gap-2">
            <Sparkles size={16} aria-hidden className="text-accent-fg" />
            <span>{t('copilot.title')}</span>
          </span>
        }
        description={t('copilot.description')}
      >
        <form id="workflow-copilot-form" onSubmit={generate} className="flex flex-col gap-3.5">
          <div className="flex flex-wrap gap-1.5">
            {EXAMPLE_KEYS.map(key => (
              <button
                key={key}
                type="button"
                disabled={copilot.isPending}
                onClick={() => setPrompt(t(`copilot.examples.${key}`))}
                className="motion-fast rounded-full border border-line bg-bg/60 px-2.5 py-1 text-xs text-muted transition-colors hover:border-line-strong hover:bg-panel-2 hover:text-fg disabled:opacity-50"
              >
                {t(`copilot.exampleLabels.${key}`)}
              </button>
            ))}
          </div>

          <Textarea
            data-autofocus
            rows={4}
            aria-label={t('copilot.promptLabel')}
            placeholder={t('copilot.promptPlaceholder')}
            value={prompt}
            disabled={copilot.isPending}
            onChange={e => setPrompt(e.target.value)}
            onKeyDown={e => {
              if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
                e.preventDefault();
                generate();
              }
            }}
          />

          <div className="flex flex-wrap items-center justify-between gap-2">
            {hasCurrentSteps ? (
              <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-muted">
                <Switch checked={refineCurrent} disabled={copilot.isPending} onCheckedChange={setRefineCurrent} />
                <span>{t('copilot.refineCurrent')}</span>
              </label>
            ) : (
              <span className="text-xs text-dim">{t('copilot.draftSafetyNote')}</span>
            )}
            <Button type="submit" variant={candidate ? 'secondary' : 'primary'} disabled={!prompt.trim() || copilot.isPending}>
              {copilot.isPending ? <Spinner size={13} /> : <Wand2 size={14} aria-hidden />}
              <span>{copilot.isPending ? t('copilot.generating') : t(candidate ? 'copilot.regenerate' : 'copilot.generate')}</span>
            </Button>
          </div>
        </form>

        {copilot.isError && (
          <div role="alert" className="ui-reveal flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
            <AlertCircle size={15} aria-hidden className="mt-0.5 shrink-0" />
            <span>{copilot.error.message}</span>
          </div>
        )}

        {candidate && (
          <div className="ui-reveal flex flex-col gap-3 rounded-xl border border-line-strong bg-bg/50 p-3.5">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div className="min-w-0 flex-1">
                <p className="m-0 text-sm font-semibold text-fg">{candidate.name || t('editor.newName')}</p>
                {candidate.summary && <p className="m-0 mt-1 text-xs leading-5 text-muted">{candidate.summary}</p>}
              </div>
              {candidate.issues.length === 0 ? (
                <Badge tone="ok">
                  <span className="inline-flex items-center gap-1">
                    <CheckCircle2 size={11} aria-hidden />
                    {t('copilot.validDraft')}
                  </span>
                </Badge>
              ) : (
                <Badge tone="warn">{t('copilot.issuesCount', { count: candidate.issues.length })}</Badge>
              )}
            </div>

            <div className="flex flex-col gap-1.5">
              <div className="flex items-center gap-2 rounded-lg border border-line bg-panel px-2.5 py-1.5 text-xs">
                {TriggerIcon && <TriggerIcon size={13} aria-hidden className="shrink-0 text-wf-trigger" />}
                <span className="font-medium text-fg">{t(`trigger.type.${candidate.definition.trigger.type}`)}</span>
                <span className="min-w-0 flex-1 truncate text-muted">{triggerSummary(candidate.definition.trigger)}</span>
              </div>

              <ol className="m-0 flex max-h-52 list-none flex-col gap-1 overflow-y-auto overscroll-contain p-0">
                {candidate.definition.steps.map(step => (
                  <li key={step.id} className="flex items-center gap-2 rounded-lg border border-line bg-panel px-2.5 py-1.5 text-xs">
                    <TypeMark type={step.type} size="sm" />
                    <div className="min-w-0 flex-1">
                      <span className="block truncate font-medium text-fg">{step.name || step.id}</span>
                      <span className="block truncate text-[11px] text-muted">{stepSummary(step)}</span>
                    </div>
                    <code className="shrink-0 rounded bg-panel-2 px-1.5 font-mono text-[10px] text-dim">{step.id}</code>
                  </li>
                ))}
              </ol>
            </div>

            {candidate.issues.length > 0 && (
              <div className="rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs text-warn">
                <p className="m-0 font-semibold">{t('copilot.remainingIssues')}</p>
                <ul className="m-0 mt-1 flex list-disc flex-col gap-0.5 pl-4">
                  {candidate.issues.map((issue, idx) => (
                    <li key={idx}>
                      {issue.step ? `${issue.step}: ` : ''}
                      {issueText(issue)}
                    </li>
                  ))}
                </ul>
              </div>
            )}

            <p className="m-0 text-[11px] text-dim">{t('copilot.applySafetyHint')}</p>
          </div>
        )}

        <DialogFooter>
          <Button onClick={handleClose}>{t('cancel')}</Button>
          {candidate && (
            <Button variant="primary" onClick={applyCandidate}>
              <Sparkles size={14} aria-hidden />
              <span>{t('copilot.applyToCanvas')}</span>
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
