import { Upload, X } from 'lucide-react';
import { useEffect, useId, useRef, useState, type DragEvent, type KeyboardEvent } from 'react';
import { Button } from '../../ui';
import { docTypeLabel, docTypes, useImportDocuments, type DocType } from './api';

const accepted = '.md,.markdown,.txt,.text,.log,.docx,.pdf';

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

const fieldClass = 'h-8 rounded-lg border border-line bg-bg px-2.5 text-[13px] text-fg';

/** The dialog for importing documents; shared by the search page and the knowledge page. */
export function ImportDialog({ onClose }: { onClose: () => void }) {
  const [files, setFiles] = useState<File[]>([]);
  const [type, setType] = useState<DocType | ''>('');
  const [owner, setOwner] = useState('');
  const [dragging, setDragging] = useState(false);
  const importing = useImportDocuments();
  const dialog = useRef<HTMLDivElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const titleId = useId();
  const result = importing.data;

  useEffect(() => {
    dialog.current?.focus();
  }, []);

  function addFiles(list: FileList | null) {
    if (!list || importing.isPending) return;
    importing.reset();
    setFiles(current => [...current, ...Array.from(list)]);
  }

  function onDrop(event: DragEvent) {
    event.preventDefault();
    setDragging(false);
    addFiles(event.dataTransfer.files);
  }

  function onKeyDown(event: KeyboardEvent) {
    if (event.key === 'Escape' && !importing.isPending) {
      event.stopPropagation();
      onClose();
      return;
    }
    if (event.key !== 'Tab' || !dialog.current) return;
    // Keep focus inside the dialog.
    const focusable = Array.from(dialog.current.querySelectorAll<HTMLElement>('button:not(:disabled), input:not(:disabled), select:not(:disabled)'));
    if (focusable.length === 0) return;
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (event.shiftKey && (document.activeElement === first || document.activeElement === dialog.current)) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  }

  return (
    <div className="fixed inset-0 z-50 grid place-items-center bg-black/60 p-4" onKeyDown={onKeyDown}>
      <div
        ref={dialog}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        className="flex max-h-full w-full max-w-[560px] flex-col rounded-[10px] border border-line bg-panel outline-none"
      >
        <div className="flex items-center gap-3 border-b border-panel-2 px-4 py-3">
          <h2 id={titleId} className="min-w-0 flex-1 text-sm font-semibold">导入文档</h2>
          <button type="button" aria-label="关闭" onClick={onClose} disabled={importing.isPending} className="grid size-7 place-items-center rounded-md text-dim hover:bg-panel-2 hover:text-fg disabled:opacity-60">
            <X size={15} aria-hidden />
          </button>
        </div>

        <div className="flex min-h-0 flex-col gap-4 overflow-y-auto px-4 py-4">
          {!result && (
            <>
              <div
                onDragOver={event => { event.preventDefault(); setDragging(true); }}
                onDragLeave={() => setDragging(false)}
                onDrop={onDrop}
                className={`flex flex-col items-center gap-2 rounded-lg border border-dashed px-4 py-6 text-center ${dragging ? 'border-accent-fg bg-accent-soft' : 'border-line-strong'}`}
              >
                <Upload size={20} className="text-dim" aria-hidden />
                <p className="text-[13px] text-muted">把文件拖到这里，或者</p>
                <Button onClick={() => picker.current?.click()} disabled={importing.isPending}>选择文件</Button>
                <input ref={picker} type="file" multiple accept={accepted} aria-label="选择要导入的文件" className="hidden" onChange={event => { addFiles(event.target.files); event.target.value = ''; }} />
                <p className="text-xs text-dim">支持 Markdown、纯文本、Word（.docx）和 PDF</p>
              </div>

              {files.length > 0 && (
                <ul aria-label="已选文件" className="m-0 flex max-h-44 list-none flex-col overflow-y-auto rounded-lg border border-line p-0">
                  {files.map((file, index) => (
                    <li key={`${file.name}-${index}`} className="flex items-center gap-2 border-t border-panel-2 px-3 py-1.5 text-[13px] first:border-t-0">
                      <span className="min-w-0 flex-1 truncate">{file.webkitRelativePath || file.name}</span>
                      <span className="shrink-0 text-xs text-dim">{formatSize(file.size)}</span>
                      <button type="button" aria-label={`移除 ${file.name}`} disabled={importing.isPending} onClick={() => setFiles(current => current.filter((_, at) => at !== index))} className="grid size-6 shrink-0 place-items-center rounded text-dim hover:bg-panel-2 hover:text-fg disabled:opacity-60">
                        <X size={13} aria-hidden />
                      </button>
                    </li>
                  ))}
                </ul>
              )}

              <div className="flex flex-wrap gap-x-4 gap-y-3">
                <label className="flex min-w-[180px] flex-1 flex-col gap-1 text-xs text-dim">
                  类型
                  <select value={type} onChange={event => setType(event.target.value as DocType | '')} disabled={importing.isPending} className={fieldClass}>
                    <option value="">按文件自动判断</option>
                    {docTypes.map(value => <option key={value} value={value}>{docTypeLabel[value]}</option>)}
                  </select>
                  <span>文件自己在开头写了 type 的以文件为准</span>
                </label>
                <label className="flex min-w-[180px] flex-1 flex-col gap-1 text-xs text-dim">
                  维护人（可不填）
                  <input value={owner} onChange={event => setOwner(event.target.value)} disabled={importing.isPending} className={fieldClass} />
                </label>
              </div>

              <p className="text-xs text-dim">路径相同的文档会被这次导入替换，包括别人导入的。</p>

              {importing.isError && (
                <p role="alert" className="text-[13px] leading-5 text-bad">{importing.error.message}</p>
              )}
            </>
          )}

          {result && (
            <div className="flex flex-col gap-2" role="status">
              <p className="text-sm font-semibold">成功 {result.imported} 个，失败 {result.failed} 个</p>
              <ul className="m-0 flex max-h-72 list-none flex-col overflow-y-auto rounded-lg border border-line p-0">
                {result.items.map((item, index) => (
                  <li key={`${item.file}-${index}`} className="flex flex-col gap-0.5 border-t border-panel-2 px-3 py-2 text-[13px] leading-5 first:border-t-0">
                    {item.ok && item.document ? (
                      <>
                        <span className="font-medium">{item.document.title}</span>
                        <span className="text-xs text-muted">
                          <span className="font-mono">{item.file}</span> · {item.replaced ? '已更新' : '新导入'} · {item.document.chunks} 个分块
                        </span>
                      </>
                    ) : (
                      <>
                        <span className="font-mono text-xs">{item.file}</span>
                        <span className="text-bad">{item.error || '导入失败'}</span>
                      </>
                    )}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>

        <div className="flex items-center justify-end gap-2 border-t border-panel-2 px-4 py-3">
          {importing.isPending && <span role="status" className="mr-auto text-[13px] text-muted">正在导入 {files.length} 个文件</span>}
          {result ? (
            <Button variant="primary" onClick={onClose}>完成</Button>
          ) : (
            <>
              <Button onClick={onClose} disabled={importing.isPending}>取消</Button>
              <Button variant="primary" disabled={files.length === 0 || importing.isPending} onClick={() => importing.mutate({ files, type, owner })}>
                {importing.isError ? '重试' : files.length > 0 ? `导入 ${files.length} 个文件` : '导入'}
              </Button>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
