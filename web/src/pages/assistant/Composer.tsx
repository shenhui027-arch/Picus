import { ArrowUp, Square } from 'lucide-react';
import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react';
import { Link } from 'react-router';
import { useAssistantTools, type ModelList } from './api';

const pill = 'inline-flex min-h-7 items-center rounded-full border border-line bg-transparent px-2.5 text-[13px] font-medium text-muted hover:bg-panel-2 hover:text-fg';

/** The tools the agent may call this period: all of them read-only. */
function ToolsPopover() {
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const tools = useAssistantTools(open);
  useEffect(() => {
    if (!open) return;
    const close = (event: MouseEvent) => {
      if (!box.current?.contains(event.target as Node)) setOpen(false);
    };
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpen(false);
    };
    document.addEventListener('mousedown', close);
    document.addEventListener('keydown', escape);
    return () => {
      document.removeEventListener('mousedown', close);
      document.removeEventListener('keydown', escape);
    };
  }, [open]);
  return (
    <div ref={box} className="relative">
      <button type="button" aria-expanded={open} aria-label="查看助手可用的工具" onClick={() => setOpen(value => !value)} className={pill}>
        工具：全部只读
      </button>
      {open && (
        <div role="dialog" aria-label="助手可用的工具" className="absolute bottom-full left-0 z-10 mb-2 flex max-h-80 w-[380px] max-w-[80vw] flex-col gap-2 overflow-y-auto rounded-[10px] border border-line-strong bg-panel p-3 shadow-lg">
          <p className="m-0 text-[13px] leading-5 text-muted">这一期助手只能调用只读工具：查数据、查资料，不会改动任何被管环境。</p>
          {tools.isPending && <p className="m-0 text-[13px] text-dim">正在读取工具清单…</p>}
          {tools.isError && <p role="alert" className="m-0 text-[13px] text-bad">读不到工具清单：{tools.error.message}</p>}
          {tools.data && tools.data.items.length === 0 && <p className="m-0 text-[13px] text-dim">当前没有可用的工具。</p>}
          {tools.data?.items.map(tool => (
            <div key={tool.name} className="flex flex-col">
              <span className="font-mono text-[13px] font-medium">{tool.name}</span>
              <span className="text-xs leading-[18px] text-muted">{tool.description}</span>
            </div>
          ))}
        </div>
      )}
    </div>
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
            还没有配置模型。{' '}
            {isAdmin ? (
              <>
                请先到 <Link to="/settings/models" className="text-accent-fg hover:underline">设置 → 模型</Link> 添加并设为默认。
              </>
            ) : (
              '请联系管理员配置。'
            )}
          </p>
        )}
        {modelsError && !missing && <p role="alert" className="m-0 text-[13px] leading-5 text-bad">读不到模型列表：{modelsError}。刷新页面重试。</p>}
        <label>
          <span className="sr-only">给助手的消息</span>
          <textarea
            ref={inputRef}
            rows={1}
            value={draft}
            disabled={missing}
            placeholder={missing ? '配置模型后才能提问' : '问点什么，Enter 发送，Shift+Enter 换行'}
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
          <label className="inline-flex items-center">
            <span className="sr-only">模型</span>
            <select
              value={modelId ?? ''}
              disabled={enabled.length === 0}
              onChange={event => setPicked(Number(event.target.value))}
              className={`${pill} max-w-[220px] appearance-none truncate pr-3 disabled:opacity-60`}
            >
              {modelsLoading && <option value="">读取模型…</option>}
              {!modelsLoading && enabled.length === 0 && <option value="">无可用模型</option>}
              {enabled.map(model => (
                <option key={model.id} value={model.id}>
                  {model.name}
                  {model.id === defaultId ? '（默认）' : ''}
                </option>
              ))}
            </select>
          </label>
          <ToolsPopover />
          <button
            type="button"
            aria-pressed={useKnowledge}
            onClick={() => setUseKnowledge(value => !value)}
            className={`${pill} ${useKnowledge ? 'border-accent-fg/60 bg-accent-soft text-accent-text hover:bg-accent-soft hover:text-accent-text' : ''}`}
          >
            引用知识库
          </button>
          {busy ? (
            <button type="button" aria-label="停止生成" title="停止生成" onClick={onStop} className="ml-auto grid size-9 place-items-center rounded-full border-0 bg-accent text-white hover:brightness-110">
              <Square size={14} fill="currentColor" aria-hidden />
            </button>
          ) : (
            <button type="button" aria-label="发送" title="发送" disabled={!canSend} onClick={submit} className="ml-auto grid size-9 place-items-center rounded-full border-0 bg-accent text-white hover:brightness-110 disabled:cursor-not-allowed disabled:opacity-40">
              <ArrowUp size={16} aria-hidden />
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
