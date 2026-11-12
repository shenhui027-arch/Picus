import { useState, type ChangeEvent } from 'react';
import { Button, StatusPill } from '../../ui';
import { useImportSkills, type ImportResult } from './api';
import { Dialog } from './parts';
import { strings as s } from './strings';

/** Reads a skill bundle file, sends it, and lists what happened to each skill. */
export function ImportDialog({ open, onDone }: { open: boolean; onDone: () => void }) {
  const importSkills = useImportSkills();
  const [problem, setProblem] = useState('');
  const [results, setResults] = useState<ImportResult[] | null>(null);

  async function choose(event: ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0];
    event.target.value = '';
    if (!file) return;
    setProblem('');
    setResults(null);
    let bundle: unknown;
    try {
      bundle = JSON.parse(await file.text());
    } catch {
      setProblem(s.invalidFile);
      return;
    }
    if (!bundle || typeof bundle !== 'object' || !Array.isArray((bundle as { skills?: unknown }).skills)) {
      setProblem(s.invalidFile);
      return;
    }
    importSkills.mutate(bundle, { onSuccess: data => setResults(data.results) });
  }

  const created = results?.filter(item => item.status === 'created').length ?? 0;
  return (
    <Dialog
      open={open} title={s.importTitle} onClose={onDone}
      footer={<Button className="ml-auto" variant={results ? 'primary' : 'secondary'} onClick={onDone}>{results ? s.done : s.cancel}</Button>}
    >
      <div className="flex flex-col gap-3 px-5 py-4">
        <p className="text-[13px] leading-5 text-muted">{s.importHelp}</p>
        <input
          type="file" accept="application/json,.json" aria-label={s.importFileLabel} onChange={event => void choose(event)} disabled={importSkills.isPending}
          className="text-[13px] file:mr-3 file:h-8 file:cursor-pointer file:rounded-lg file:border file:border-line-strong file:bg-panel file:px-3 file:text-[13px] file:text-fg"
        />
        {importSkills.isPending && <p role="status" className="text-[13px] text-muted">{s.importing}</p>}
        {problem && <p role="alert" className="text-[13px] text-bad">{problem}</p>}
        {importSkills.isError && <p role="alert" className="text-[13px] text-bad">{importSkills.error.message}</p>}
        {results && (
          <div role="status" className="flex flex-col gap-2">
            <p className="text-[13px]">{s.importSummary(results.length, created)}</p>
            <ul className="flex max-h-64 flex-col gap-1.5 overflow-y-auto">
              {results.map((item, index) => (
                <li key={index} className="flex flex-wrap items-center gap-2 text-[13px]">
                  <StatusPill tone={item.status === 'created' ? 'ok' : 'warn'}>{item.status === 'created' ? s.created : s.skipped}</StatusPill>
                  <span className="break-all font-medium">{item.name}</span>
                  {item.reason && <span className="text-xs text-dim">{item.reason}</span>}
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </Dialog>
  );
}
