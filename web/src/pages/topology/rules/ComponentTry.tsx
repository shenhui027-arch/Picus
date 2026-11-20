import { AlertTriangle, ArrowRight, CircleSlash } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { issuesOf, tryCatalog } from '../../../lib/catalog';
import { Field, Input, TagInput } from '../../../ui';
import { TryPanel } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import { catalogEntry } from '../catalog';
import { componentsDir, type ComponentHit, type ComponentTryInput, type ComponentTryResult } from './api';
import { FamilyIcon, useWords } from './words';

const validPort = (word: string) => /^\d{1,5}$/.test(word) && Number(word) >= 1 && Number(word) <= 65535;

/**
 * "试一下" for component recognition: the signals of one listening process in, what it would be
 * recognized as out, against the form as it stands (not yet saved). `probe` fills it and runs once.
 */
export function ComponentTry({ entryKey, value, probe, onResult, className }: {
  entryKey: string;
  /** The console's layer the form would save; tried in place of the saved one. */
  value: unknown;
  probe?: ComponentTryInput;
  onResult?: (result: ComponentTryResult | null) => void;
  className?: string;
}) {
  const { t } = useTranslation('topoRules');
  const words = useWords();
  const [process, setProcess] = useState(probe?.process ?? '');
  const [mainClass, setMainClass] = useState(probe?.main_class ?? '');
  const [image, setImage] = useState(probe?.image ?? '');
  const [ports, setPorts] = useState<string[]>((probe?.ports ?? []).map(String));
  const [result, setResult] = useState<ComponentTryResult | null>(null);
  const [error, setError] = useState('');
  const [running, setRunning] = useState(false);
  const run = async (input?: ComponentTryInput) => {
    setRunning(true);
    setError('');
    try {
      const body: ComponentTryInput = input ?? { process: process.trim(), main_class: mainClass.trim(), image: image.trim(), ports: ports.map(Number) };
      const next = await tryCatalog<ComponentTryResult>(componentsDir, { key: entryKey, value, input: body });
      setResult(next);
      onResult?.(next);
    } catch (e) {
      const issues = issuesOf(e);
      setError(issues.length ? issues.map(i => i.message).join('；') : (e as Error).message);
      setResult(null);
      onResult?.(null);
    } finally {
      setRunning(false);
    }
  };
  // A probe from the node panel runs at once; a later one (another node) replaces it.
  const ran = useRef<ComponentTryInput | undefined>(undefined);
  useEffect(() => {
    if (!probe || ran.current === probe) return;
    ran.current = probe;
    setProcess(probe.process ?? ''); setMainClass(probe.main_class ?? ''); setImage(probe.image ?? ''); setPorts((probe.ports ?? []).map(String));
    void run(probe);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [probe]);

  return (
    <TryPanel
      className={className}
      running={running}
      onRun={() => void run()}
      error={error}
      inputs={(
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={t('try.process')}>{c => <Input {...c} className="font-mono" value={process} onChange={e => setProcess(e.target.value)} spellCheck={false} />}</Field>
          <Field label={t('try.mainClass')}>{c => <Input {...c} className="font-mono" value={mainClass} onChange={e => setMainClass(e.target.value)} spellCheck={false} />}</Field>
          <Field label={t('try.image')}>{c => <Input {...c} className="font-mono" value={image} onChange={e => setImage(e.target.value)} spellCheck={false} />}</Field>
          <Field label={t('try.ports')}>{c => <TagInput {...c} mono value={ports} onChange={setPorts} accept={validPort} max={64} />}</Field>
        </div>
      )}
      result={result && <TryOutcome result={result} words={words} />}
    />
  );
}

function hitText(hit: ComponentHit, words: ReturnType<typeof useWords>) {
  return `${words.hitField(hit.field)} ${hit.value}`;
}

function TryOutcome({ result, words }: { result: ComponentTryResult; words: ReturnType<typeof useWords> }) {
  const { t } = useTranslation('topoRules');
  const entry = catalogEntry(result.subtype || result.family);
  const family = entry?.family.display ?? result.family;
  const role = entry?.role?.display ?? result.role_name;
  const hits = result.hits ?? [];
  const others = result.others ?? [];
  const ambiguous = result.ambiguous ?? [];
  const none = result.role === '';
  return (
    <div className="flex flex-col gap-3 rounded-lg border border-line bg-panel px-3.5 py-3" aria-live="polite">
      <div className="flex flex-wrap items-center gap-2">
        {none ? <CircleSlash size={18} aria-hidden className="text-dim" /> : <FamilyIcon icon={entry?.family.icon} className="text-accent-fg" size={18} />}
        <span className="text-sm font-semibold">
          {none ? t('try.none') : result.role === 'middleware' ? family : t(`try.as.${result.role}`, { family: family || t('try.unknownFamily') })}
        </span>
        {role && !none && result.role === 'middleware' && <><ArrowRight size={13} aria-hidden className="text-dim" /><span className="text-sm">{role}</span></>}
        {result.identity && <span className="ml-auto rounded bg-panel-2 px-1.5 text-xs leading-5 text-muted">{t(`identity.${result.identity}`)}</span>}
      </div>
      {hits.length > 0 && (
        <ul className="m-0 flex list-none flex-wrap gap-1.5 p-0">
          {hits.map(hit => (
            <li key={`${hit.role ?? ''}|${hit.field}|${hit.value}`} className="ui-reveal inline-flex items-center gap-1 rounded-md bg-accent-soft px-2 py-0.5 text-xs text-accent-text">
              <span className="opacity-80">{words.hitField(hit.field)}</span>
              <span className="font-mono">{hit.value}</span>
              {hit.role && <span className="opacity-70">· {words.roleName(result.family, hit.role)}</span>}
            </li>
          ))}
        </ul>
      )}
      {(result.ports ?? []).length > 0 && (
        <div className="flex flex-wrap gap-1.5 text-xs">
          {(result.ports ?? []).map(p => (
            <span key={p.port} className={cx('rounded-md border px-2 py-0.5 font-mono tabular-nums', p.declared ? 'border-line text-fg' : 'border-dashed border-line text-dim')}>
              {p.port}{p.use && <span className="ml-1 font-sans text-muted">{words.portUse(p.use)}</span>}
            </span>
          ))}
        </div>
      )}
      {ambiguous.length > 0 && (
        <div className="ui-reveal flex items-start gap-2 rounded-md border border-warn/40 bg-warn-soft px-2.5 py-2 text-[13px] text-warn">
          <AlertTriangle size={14} aria-hidden className="mt-0.5 shrink-0" />
          <div className="flex flex-col gap-1">
            {ambiguous.map(a => <span key={a}>{t(`ambiguous.${a}`, { family })}</span>)}
            {others.filter(o => o.field !== 'port').length > 0 && (
              <span className="text-xs text-fg/80">{others.filter(o => o.field !== 'port').map(o => t('try.other', { family: catalogEntry(o.family)?.family.display ?? o.family, hit: hitText(o, words) })).join(t('try.separator'))}</span>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
