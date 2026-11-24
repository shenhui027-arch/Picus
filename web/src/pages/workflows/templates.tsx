import { ChevronDown, FilePlus2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger, Spinner } from '../../ui';
import { useTemplates, type Template } from './api';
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

/** The examples as cards, for an empty list: a blank start beside them. */
export function TemplateCards() {
  const { t } = useTranslation('workflows');
  const templates = useLocalTemplates();
  const start = useStart();
  const card = 'motion-fast flex min-h-[132px] min-w-0 flex-col gap-2 rounded-xl border border-line bg-panel p-4 text-left transition-[border-color,background-color,transform] hover:border-line-strong hover:bg-panel-2/40 active:scale-[0.99]';
  return (
    <div className="grid grid-cols-[repeat(auto-fill,minmax(240px,1fr))] gap-3.5">
      {templates.data?.items.map(template => (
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
