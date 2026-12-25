import { ArrowRight, ChevronDown, Clock, FilePlus2, Play, Sparkles } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { Badge, Button, buttonClass, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger, Spinner, toast, Tooltip } from '../../ui';
import { usePageTemplates } from '../reports/api';
import { CoverPreview } from '../reports/blocks/Thumbnails';
import { buildTemplateSnapshot } from '../reports/templatePreview';
import { useEnableTemplate, useTemplates, type Template, type Workflow } from './api';
import { TypeMark, triggerIcons } from './parts';

/** What an example is for: the first sentence of its description. What it needs set up first, the editor points out where it matters. */
function purpose(text: string): string {
  const match = /^.*?(?:[。！？]|[.!?](?=\s|$))/.exec(text);
  return (match ? match[0] : text).trim();
}

/** The examples in the language the console is showing. */
function useLocalTemplates() {
  const { i18n } = useTranslation();
  return useTemplates(i18n.language);
}

/** Opens the editor on a new draft: blank, or a copy of an example (nothing is saved until the person saves). */
function useStart() {
  const navigate = useNavigate();
  return (template?: Template) => navigate('/workflows/new', { state: template ? { template } : null });
}

/** "New workflow": a blank one, or one of the examples to start from. */
export function NewWorkflowMenu() {
  const { t } = useTranslation('workflows');
  const templates = useLocalTemplates();
  const start = useStart();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="primary">{t('create')}<ChevronDown size={14} aria-hidden /></Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent className="w-80">
        <DropdownMenuItem onSelect={() => start()}><FilePlus2 size={14} aria-hidden className="text-muted" />{t('templates.blank')}</DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuLabel>{t('templates.fromExample')}</DropdownMenuLabel>
        {templates.isPending && <p className="m-0 flex items-center gap-2 px-2.5 py-1.5 text-xs text-dim"><Spinner size={12} />{t('loading')}</p>}
        {templates.isError && <p className="m-0 px-2.5 py-1.5 text-xs text-bad">{templates.error.message}</p>}
        {templates.data?.items.map(template => {
          const Icon = triggerIcons[template.definition.trigger.type];
          return (
            <DropdownMenuItem key={template.key} onSelect={() => start(template)} className="h-auto py-1.5">
              <Icon size={14} aria-hidden className="mt-0.5 shrink-0 self-start text-muted" />
              <span className="flex min-w-0 flex-col gap-0.5">
                <span className="truncate">{template.name}</span>
                <span className="whitespace-normal text-xs leading-[18px] text-muted">{purpose(template.description)}</span>
              </span>
            </DropdownMenuItem>
          );
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function PresetBriefCard({
  tpl,
  existingWorkflow,
  isAdmin,
  enabling,
  onEnable,
  onCustomize,
}: {
  tpl: Template;
  existingWorkflow?: Workflow;
  isAdmin: boolean;
  enabling: boolean;
  onEnable: () => void;
  onCustomize: () => void;
}) {
  const { t } = useTranslation('workflows');
  const { t: tReports } = useTranslation('reports');
  const pageTemplates = usePageTemplates();
  const pageTpl = pageTemplates.data?.items.find(item => item.key === tpl.key);

  const snapshot = useMemo(
    () =>
      pageTpl
        ? buildTemplateSnapshot(pageTpl, true, tReports, {
            title: tpl.name,
            summary: tpl.description,
            sampleKey: tpl.key,
          })
        : undefined,
    [pageTpl, tReports, tpl.name, tpl.description, tpl.key],
  );

  const siteTimezone = useTimezone();
  const cron = tpl.definition.trigger.cron?.trim() ?? '';
  const timezone = tpl.definition.trigger.timezone?.trim() ?? '';
  const minutes = tpl.definition.trigger.interval_minutes ?? 1440;
  const freqLabel = cron
    ? t('trigger.summary.cron', { cron })
    : minutes >= 43200
      ? t('templates.monthly')
      : minutes >= 10080
        ? t('templates.weekly')
        : t('templates.daily');
  const cronTooltip = cron
    ? (timezone
      ? t('trigger.summary.cronTz', { cron, timezone })
      : t('trigger.siteTimezone', { timezone: siteTimezone || 'UTC' }))
    : '';
  const stopped = existingWorkflow?.enabled === false;
  const scheduleBadge = (
    <Badge tone="info">
      <span className={cron ? 'inline-flex items-center gap-1 font-mono' : 'inline-flex items-center gap-1'}>
        <Clock size={11} aria-hidden className="shrink-0" />
        {freqLabel}
      </span>
    </Badge>
  );

  const enableButton = (
    <Button
      size="sm"
      variant="secondary"
      disabled={!isAdmin || enabling}
      onClick={onEnable}
    >
      {enabling ? <Spinner size={12} /> : <Play size={12} aria-hidden />}
      <span>{enabling ? t('templates.enabling') : t(stopped ? 'templates.reenable' : 'templates.enableNow')}</span>
    </Button>
  );

  return (
    <article className="group flex min-w-0 flex-col overflow-hidden rounded-xl border border-line bg-panel transition-[border-color,box-shadow] motion-fast hover:border-line-strong hover:shadow-float">
      {pageTpl ? (
        <CoverPreview
          snapshot={snapshot}
          title={tpl.name}
          summary={tpl.description}
          example
        />
      ) : (
        <div className="h-[200px] w-full border-b border-line bg-code-bg p-3">
          <div className="ui-skeleton h-full w-full rounded-lg" />
        </div>
      )}

      <div className="flex flex-1 flex-col justify-between gap-2.5 px-3.5 pb-3.5">
        <div className="space-y-2">
          <div className="flex flex-wrap items-center gap-1.5">
            {cron ? (
              <Tooltip content={cronTooltip}>
                <span tabIndex={0} className="inline-flex">
                  {scheduleBadge}
                </span>
              </Tooltip>
            ) : (
              scheduleBadge
            )}
            <Badge tone="ok">{t('templates.noModel')}</Badge>
            {existingWorkflow && (
              <span className="ml-auto">
                <Badge tone="neutral">{t(stopped ? 'templates.disabled' : 'templates.added')}</Badge>
              </span>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-1 rounded-lg border border-panel-2 bg-bg/50 px-2 py-1.5">
            <TypeMark type="trigger" trigger="schedule" size="sm" />
            <ArrowRight size={11} aria-hidden className="text-dim" />
            <TypeMark type="query" size="sm" />
            <span className="font-mono text-[11px] tabular-nums text-muted">
              ×{tpl.definition.steps.filter(s => s.type === 'query').length}
            </span>
            <ArrowRight size={11} aria-hidden className="text-dim" />
            <TypeMark type="page" size="sm" />
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-panel-2 pt-2.5">
          <Button size="sm" variant="ghost" onClick={onCustomize}>
            {t('templates.customize')}
          </Button>
          {existingWorkflow && (!stopped || !isAdmin) ? (
            <Link to={`/workflows/${existingWorkflow.id}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
              {t('templates.viewWorkflow')}
            </Link>
          ) : isAdmin ? (
            enableButton
          ) : (
            <Tooltip content={t('list.adminOnly')}>
              <span tabIndex={0} className="inline-flex">
                {enableButton}
              </span>
            </Tooltip>
          )}
        </div>
      </div>
    </article>
  );
}

/** One-click deterministic brief presets (daily health brief, capacity forecast, security posture). */
export function PresetBriefCards({ existingWorkflows = [], onEnableExisting }: {
  existingWorkflows?: Workflow[];
  onEnableExisting: (id: number) => void;
}) {
  const { t, i18n } = useTranslation('workflows');
  const navigate = useNavigate();
  const isAdmin = useIsAdmin();
  const templates = useLocalTemplates();
  const enable = useEnableTemplate();
  const start = useStart();

  const briefs = (templates.data?.items ?? []).filter(item => item.can_enable);
  if (templates.isPending) {
    return (
      <div aria-hidden className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 xl:grid-cols-4">
        {Array.from({ length: 4 }).map((_, idx) => (
          <div key={idx} className="overflow-hidden rounded-xl border border-line bg-panel">
            <div className="ui-skeleton h-[200px]" />
            <div className="space-y-2 p-4">
              <div className="ui-skeleton h-4 w-1/2 rounded" />
              <div className="ui-skeleton h-3 w-4/5 rounded" />
            </div>
          </div>
        ))}
      </div>
    );
  }
  if (briefs.length === 0) return null;

  const existingByKey = new Map<string, Workflow>();
  for (const workflow of existingWorkflows) {
    if (!workflow.preset_key) continue;
    const existing = existingByKey.get(workflow.preset_key);
    // Match the server's selection for historical presets with the same key.
    if (!existing || (workflow.enabled !== existing.enabled ? workflow.enabled : workflow.id < existing.id)) {
      existingByKey.set(workflow.preset_key, workflow);
    }
  }

  async function enablePreset(tpl: Template) {
    const existing = existingByKey.get(tpl.key);
    if (existing) {
      onEnableExisting(existing.id);
      return;
    }
    try {
      const { data: workflow, status } = await enable.mutateAsync({ key: tpl.key, lang: i18n.language });
      if (!workflow.enabled) {
        onEnableExisting(workflow.id);
        return;
      }
      if (status === 201) toast({ title: t('templates.enabledToast', { name: workflow.name }), tone: 'ok' });
      void navigate(`/workflows/${workflow.id}`);
    } catch (error) {
      toast({ title: t('templates.enableFailed'), description: error instanceof Error ? error.message : undefined, tone: 'bad' });
    }
  }

  return (
    <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 xl:grid-cols-4">
      {briefs.map(tpl => (
        <PresetBriefCard
          key={tpl.key}
          tpl={tpl}
          existingWorkflow={existingByKey.get(tpl.key)}
          isAdmin={isAdmin}
          enabling={enable.isPending && enable.variables?.key === tpl.key}
          onCustomize={() => start(tpl)}
          onEnable={() => void enablePreset(tpl)}
        />
      ))}
    </div>
  );
}

/** The examples as cards, for an empty list: a blank start beside them. */
export function TemplateCards() {
  const { t } = useTranslation('workflows');
  const templates = useLocalTemplates();
  const start = useStart();
  const examples = (templates.data?.items ?? []).filter(item => !item.can_enable);
  const card = 'motion-fast flex min-h-[132px] min-w-0 flex-col gap-2 rounded-xl border border-line bg-panel p-4 text-left transition-[border-color,background-color,transform] hover:border-line-strong hover:bg-panel-2/40 motion-safe:active:scale-[0.99]';
  return (
    <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 xl:grid-cols-4">
      {examples.map(template => (
        <button key={template.key} type="button" onClick={() => start(template)} className={card}>
          <span className="flex items-center gap-1">
            {[...new Set(template.definition.steps.map(step => step.type))].map(type => <TypeMark key={type} type={type} size="sm" />)}
          </span>
          <span className="[overflow-wrap:anywhere] text-[13px] font-semibold">{template.name}</span>
          <span className="[overflow-wrap:anywhere] text-xs leading-[18px] text-muted">{purpose(template.description)}</span>
        </button>
      ))}
      <button type="button" onClick={() => start()} className={`${card} items-center justify-center border-dashed text-muted hover:text-fg`}>
        <FilePlus2 size={18} aria-hidden />
        <span className="text-[13px]">{t('templates.blank')}</span>
      </button>
    </div>
  );
}

export function BriefPresetHeader({ open, onToggle }: { open?: boolean; onToggle?: () => void }) {
  const { t } = useTranslation('workflows');
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <h2 className="m-0 inline-flex items-center gap-2 text-sm font-semibold text-fg">
          <Sparkles size={14} aria-hidden className="shrink-0 text-accent-fg" />{t('templates.briefSection')}
        </h2>
        <span className="text-xs text-dim">{t('templates.briefHint')}</span>
      </div>
      {onToggle && open !== undefined && (
        <Button size="sm" variant="ghost" aria-expanded={open} onClick={onToggle}>
          {open ? t('templates.hidePresets') : t('templates.showPresets')}
        </Button>
      )}
    </div>
  );
}
