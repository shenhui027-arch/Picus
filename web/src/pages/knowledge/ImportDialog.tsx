import { Upload, X } from 'lucide-react';
import { useId, useRef, useState, type DragEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { errorText } from '../../lib/api';
import { Button, Dialog, DialogContent, DialogFooter, Field, InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Tooltip } from '../../ui';
import { docTypes, useImportDocuments, type DocType } from './api';

const accepted = '.md,.markdown,.txt,.text,.log,.docx,.pdf';
/** Radix Select cannot hold an empty value, so "detect from file" is this stand-in. */
const auto = 'auto';

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

/** The dialog for importing documents; shared by the search page and the knowledge page. */
export function ImportDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation('knowledge');
  const [files, setFiles] = useState<File[]>([]);
  const [type, setType] = useState<DocType | ''>('');
  const [owner, setOwner] = useState('');
  const [dragging, setDragging] = useState(false);
  const importing = useImportDocuments();
  const picker = useRef<HTMLInputElement>(null);
  const typeId = useId();
  const result = importing.data;
  const busy = importing.isPending;

  /** A file's failure reason: translated by its code, the server's own text when there is no translation. */
  function reason(item: { error?: string; code?: string }): string {
    return errorText(item.code, null, item.error || t('import.failed'));
  }

  function addFiles(list: FileList | null) {
    if (!list || busy) return;
    importing.reset();
    setFiles(current => [...current, ...Array.from(list)]);
  }

  function onDrop(event: DragEvent) {
    event.preventDefault();
    setDragging(false);
    addFiles(event.dataTransfer.files);
  }

  return (
    // Closing is refused while the upload is running.
    <Dialog open onOpenChange={open => !open && !busy && onClose()}>
      <DialogContent size="lg" title={t('import.title')} onEscapeKeyDown={event => busy && event.preventDefault()} onInteractOutside={event => event.preventDefault()}>
        <div className="flex min-h-0 flex-col gap-4 overflow-y-auto overscroll-contain">
          {!result && (
            <>
              <div
                onDragOver={event => { event.preventDefault(); setDragging(true); }}
                // Moving onto the hint or the button inside is not leaving.
                onDragLeave={event => !event.currentTarget.contains(event.relatedTarget as Node | null) && setDragging(false)}
                onDrop={onDrop}
                className={`motion-fast flex flex-col items-center gap-2 rounded-lg border border-dashed px-4 py-6 text-center transition-colors ${dragging ? 'border-accent-fg bg-accent-soft' : 'border-line-strong'}`}
              >
                <Upload size={20} className="text-dim" aria-hidden />
                <p className="text-[13px] text-muted">{t('import.dropHint')}</p>
                <Button onClick={() => picker.current?.click()} disabled={busy}>{t('import.choose')}</Button>
                <input ref={picker} type="file" multiple accept={accepted} aria-label={t('import.chooseLabel')} className="hidden" onChange={event => { addFiles(event.target.files); event.target.value = ''; }} />
                <p className="text-xs text-dim">{t('import.formats')}</p>
              </div>

              {files.length > 0 && (
                <ul aria-label={t('import.selectedFiles')} className="m-0 flex shrink-0 list-none flex-col rounded-lg border border-line p-0">
                  {files.map((file, index) => (
                    <li key={`${file.name}-${index}`} className="flex items-center gap-2 border-t border-panel-2 px-3 py-1.5 text-[13px] first:border-t-0">
                      <span className="min-w-0 flex-1 truncate">{file.webkitRelativePath || file.name}</span>
                      <span className="shrink-0 text-xs text-dim">{formatSize(file.size)}</span>
                      <Tooltip content={t('import.removeFile', { name: file.name })}>
                        <button
                          type="button"
                          aria-label={t('import.removeFile', { name: file.name })}
                          disabled={busy}
                          onClick={() => setFiles(current => current.filter((_, at) => at !== index))}
                          className="motion-fast grid size-6 shrink-0 place-items-center rounded text-dim transition-colors hover:bg-panel-2 hover:text-fg disabled:opacity-60"
                        >
                          <X size={13} aria-hidden />
                        </button>
                      </Tooltip>
                    </li>
                  ))}
                </ul>
              )}

              <div className="flex flex-wrap gap-x-4 gap-y-3">
                <div className="flex min-w-[180px] flex-1 flex-col gap-1">
                  <div className="flex items-center gap-1">
                    <label htmlFor={typeId} className="text-[13px] font-medium">{t('import.type')}</label>
                    <InfoTip>{t('import.typeTip')}</InfoTip>
                  </div>
                  <Select value={type === '' ? auto : type} onValueChange={value => setType(value === auto ? '' : (value as DocType))} disabled={busy}>
                    <SelectTrigger id={typeId}><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value={auto}>{t('import.typeAuto')}</SelectItem>
                      {docTypes.map(value => <SelectItem key={value} value={value}>{t(`type.${value}`)}</SelectItem>)}
                    </SelectContent>
                  </Select>
                </div>
                <div className="min-w-[180px] flex-1">
                  <Field label={t('import.owner')}>
                    {control => <Input {...control} value={owner} onChange={event => setOwner(event.target.value)} disabled={busy} />}
                  </Field>
                </div>
              </div>

              <p className="text-xs text-dim">{t('import.overwrite')}</p>

              {importing.isError && <p role="alert" className="ui-reveal text-[13px] leading-5 text-bad-text">{importing.error.message}</p>}
            </>
          )}

          {result && (
            <div className="ui-reveal flex flex-col gap-2" role="status">
              <p className="text-sm font-semibold">{t('import.summary', { imported: result.imported, failed: result.failed })}</p>
              <ul className="m-0 flex shrink-0 list-none flex-col rounded-lg border border-line p-0">
                {result.items.map((item, index) => (
                  <li key={`${item.file}-${index}`} className="flex flex-col gap-0.5 border-t border-panel-2 px-3 py-2 text-[13px] leading-5 first:border-t-0">
                    {item.ok && item.document ? (
                      <>
                        <span className="font-medium">{item.document.title}</span>
                        <span className="text-xs text-muted">
                          <span className="font-mono">{item.file}</span> · {item.replaced ? t('import.updated') : t('import.imported')} · {t('import.chunks', { count: item.document.chunks })}
                        </span>
                      </>
                    ) : (
                      <>
                        <span className="font-mono text-xs">{item.file}</span>
                        <span className="text-bad-text">{reason(item)}</span>
                      </>
                    )}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>

        <DialogFooter>
          {busy && <span role="status" className="mr-auto self-center text-[13px] text-muted">{t('import.importing', { count: files.length })}</span>}
          {result ? (
            <Button variant="primary" onClick={onClose}>{t('import.done')}</Button>
          ) : (
            <>
              <Button onClick={onClose} disabled={busy}>{t('import.cancel')}</Button>
              <Button variant="primary" disabled={files.length === 0 || busy} onClick={() => importing.mutate({ files, type, owner })}>
                {importing.isError ? t('import.retry') : files.length > 0 ? t('import.submitCount', { count: files.length }) : t('import.submit')}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
