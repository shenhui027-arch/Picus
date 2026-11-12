import { ArrowUp, Square } from 'lucide-react';
import { useLayoutEffect, useState, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { InfoTip, Popover, PopoverContent, PopoverTrigger, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Tooltip } from '../../ui';
import { useAssistantTools, type ModelList } from './api';

const pill = 'motion-fast inline-flex min-h-7 items-center rounded-full border border-line bg-transparent px-2.5 text-[13px] font-medium text-muted transition-colors hover:bg-panel-2 hover:text-fg';

/** The tools the agent may call this period: all of them read-only. */
function ToolsPopover() {
  const { t } = useTranslation('assistant');
  const [open, setOpen] = useState(false);
  const tools = useAssistantTools(open);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button type="button" aria-label={t('composer.toolsLabel')} className={pill}>
          {t('composer.tools')}
        </button>
      </PopoverTrigger>
      <PopoverContent side="top" aria-label={t('composer.toolsPanel')} className="flex max-h-80 w-[380px] max-w-[80vw] flex-col gap-2 overflow-y-auto">
        {tools.isPending && <p className="m-0 text-[13px] text-dim">{t('composer.toolsLoading')}</p>}
        {tools.isError && <p role="alert" className="m-0 text-[13px] text-bad">{t('composer.toolsFailed', { reason: tools.error.message })}</p>}
        {tools.data && tools.data.items.length === 0 && <p className="m-0 text-[13px] text-dim">{t('composer.toolsEmpty')}</p>}
        {tools.data?.items.map(tool => (
          <div key={tool.name} className="flex flex-col">
            <span className="font-mono text-[13px] font-medium">{tool.name}</span>
            <span className="text-xs leading-[18px] text-muted">{tool.description}</span>
          </div>
        ))}
      </PopoverContent>
    </Popover>
  );
}

export interface SendInput {
  content: string;
  modelId: number | null;
  useKnowledge: boolean;
}

/** The input at the bottom of the page: text, model, tools, knowledge switch and the send / stop button. */
export function Composer({
  models,
  modelsLoading,
  modelsError,
  noModel,
  isAdmin,
  busy,
  draft,
  onDraft,
  inputRef,
  onSend,
  onStop,
}: {
  models: ModelList | undefined;
  modelsLoading: boolean;
  modelsError: string | undefined;
  /** The server said there is no model, even though the list looked fine. */
  noModel: boolean;
  isAdmin: boolean;
  busy: boolean;
  draft: string;
  onDraft: (value: string) => void;
  inputRef: RefObject<HTMLTextAreaElement | null>;
  onSend: (input: SendInput) => void;
  onStop: () => void;
}) {
  const { t } = useTranslation('assistant');
  const [picked, setPicked] = useState<number | null>(null);
  const [useKnowledge, setUseKnowledge] = useState(true);
  const enabled = (models?.items ?? []).filter(model => model.enabled);
  const defaultId = models?.defaults.chat ?? null;
  const modelId = enabled.find(model => model.id === picked)?.id ?? enabled.find(model => model.id === defaultId)?.id ?? enabled[0]?.id ?? null;
  const missing = noModel || (models !== undefined && enabled.length === 0);
  const canSend = !missing && !busy && draft.trim() !== '' && modelId !== null;

  useLayoutEffect(() => {
    const element = inputRef.current;
    if (!element) return;
    element.style.height = 'auto';
    element.style.height = `${Math.min(element.scrollHeight, 200)}px`;
  }, [draft, inputRef]);

  function submit() {
    if (canSend) onSend({ content: draft.trim(), modelId, useKnowledge });
  }

  return (
    <div className="flex shrink-0 justify-center bg-bg px-7 pb-5 pt-3">
      <div className="flex w-full max-w-[920px] flex-col gap-2.5 rounded-[14px] border border-line-strong bg-panel px-3.5 py-3">
        {missing && (
          <p role="status" className="m-0 text-[13px] leading-5 text-warn">
            {t('composer.noModel')}{' '}
            {isAdmin ? <Link to="/settings/models" className="motion-fast text-accent-fg transition-colors hover:underline">{t('composer.setUpModel')}</Link> : t('composer.askAdmin')}
          </p>
        )}
        {modelsError && !missing && <p role="alert" className="m-0 text-[13px] leading-5 text-bad">{t('composer.modelsFailed', { reason: modelsError })}</p>}
        <label>
          <span className="sr-only">{t('composer.inputLabel')}</span>
          <textarea
            ref={inputRef}
            rows={1}
            value={draft}
            disabled={missing}
            placeholder={t('composer.placeholder')}
            onChange={event => onDraft(event.target.value)}
            onKeyDown={event => {
              // Enter that confirms an input-method candidate must not send.
              if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && event.keyCode !== 229) {
                event.preventDefault();
                submit();
              }
            }}
            className="block max-h-[200px] w-full resize-none border-0 bg-transparent text-[15px] leading-6 text-fg outline-none placeholder:text-dim disabled:cursor-not-allowed"
          />
        </label>
        <div className="flex flex-wrap items-center gap-2">
          <Select value={modelId === null ? '' : String(modelId)} disabled={enabled.length === 0} onValueChange={value => setPicked(Number(value))}>
            <SelectTrigger aria-label={t('composer.model')} className="h-7! w-auto! max-w-[220px] rounded-full! border-line! bg-transparent! font-medium text-muted">
              <SelectValue placeholder={modelsLoading ? t('composer.modelLoading') : t('composer.modelNone')} />
            </SelectTrigger>
            <SelectContent side="top" align="start">
              {enabled.map(model => (
                <SelectItem key={model.id} value={String(model.id)}>
                  {model.name}
                  {model.id === defaultId ? t('composer.defaultMark') : ''}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <ToolsPopover />
          <InfoTip side="top">{t('composer.safetyTip')}</InfoTip>
          <button
            type="button"
            aria-pressed={useKnowledge}
            onClick={() => setUseKnowledge(value => !value)}
            className={`${pill} ${useKnowledge ? 'border-accent-fg/60 bg-accent-soft text-accent-text hover:bg-accent-soft hover:text-accent-text' : ''}`}
          >
            {t('composer.knowledge')}
          </button>
          {busy ? (
            <Tooltip content={t('composer.stopButton')}>
              <button type="button" aria-label={t('composer.stopButton')} onClick={onStop} className="motion-fast ml-auto grid size-9 place-items-center rounded-full border-0 bg-accent text-white transition-[filter] hover:brightness-110">
                <Square size={14} fill="currentColor" aria-hidden />
              </button>
            </Tooltip>
          ) : (
            <Tooltip content={t('composer.sendButton')}>
              <button type="button" aria-label={t('composer.sendButton')} disabled={!canSend} onClick={submit} className="motion-fast ml-auto grid size-9 place-items-center rounded-full border-0 bg-accent text-white transition-[filter] hover:brightness-110 disabled:cursor-not-allowed disabled:opacity-40">
                <ArrowUp size={16} aria-hidden />
              </button>
            </Tooltip>
          )}
        </div>
      </div>
    </div>
  );
}
