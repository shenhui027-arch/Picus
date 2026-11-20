import { AlertTriangle, ArrowRight } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../../lib/api';
import { issuesOf, tryCatalog } from '../../../lib/catalog';
import { Field, Input } from '../../../ui';
import { TryPanel } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import { profilesDir, type ProfileTryInput, type ProfileTryResult } from './api';
import { useWords } from './words';

/** sysDescr with the keyword that decided it marked. */
function Marked({ text, word }: { text: string; word: string }) {
  if (!word) return <>{text}</>;
  const i = text.toLowerCase().indexOf(word.toLowerCase());
  if (i < 0) return <>{text}</>;
  return <>{text.slice(0, i)}<mark className="rounded-sm bg-accent-soft px-0.5 text-accent-text">{text.slice(i, i + word.length)}</mark>{text.slice(i + word.length)}</>;
}

/**
 * "试一下" for vendor profiles: a device's sysObjectID and sysDescr in, the profile it lands on and
 * the device type out, against the form as it stands. `probe` fills it and runs once.
 */
export function ProfileTry({ entryKey, value, probe, onResult, className }: {
  entryKey: string;
  value: unknown;
  probe?: ProfileTryInput;
  onResult?: (result: ProfileTryResult | null) => void;
  className?: string;
}) {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const [oid, setOid] = useState(probe?.sys_object_id ?? '');
  const [descr, setDescr] = useState(probe?.sys_descr ?? '');
  const [result, setResult] = useState<{ input: ProfileTryInput; out: ProfileTryResult } | null>(null);
  const [error, setError] = useState('');
  const [oidError, setOidError] = useState('');
  const [running, setRunning] = useState(false);
  const run = async (input: ProfileTryInput = { sys_object_id: oid.trim(), sys_descr: descr.trim() }) => {
    setRunning(true); setError(''); setOidError('');
    try {
      const out = await tryCatalog<ProfileTryResult>(profilesDir, { key: entryKey, value, input });
      setResult({ input, out });
      onResult?.(out);
    } catch (e) {
      if (e instanceof ApiError && e.code === 'catalog.try_input' && e.details?.field === 'sys_object_id') setOidError(e.message);
      else setError(issuesOf(e).map(i => i.message).join('；') || (e as Error).message);
      setResult(null);
      onResult?.(null);
    } finally {
      setRunning(false);
    }
  };
  const ran = useRef<ProfileTryInput | undefined>(undefined);
  useEffect(() => {
    if (!probe || ran.current === probe) return;
    ran.current = probe;
    setOid(probe.sys_object_id ?? ''); setDescr(probe.sys_descr ?? '');
    void run(probe);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [probe]);
  const out = result?.out;
  const others = (out?.candidates ?? []).filter(c => c.profile !== out?.profile);
  return (
    <TryPanel
      className={className}
      running={running}
      onRun={() => void run()}
      error={error}
      inputs={(
        <div className="grid gap-3 sm:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
          <Field label="sysObjectID" error={oidError}>{c => <Input {...c} className="font-mono" value={oid} onChange={e => setOid(e.target.value)} spellCheck={false} />}</Field>
          <Field label="sysDescr">{c => <Input {...c} className="font-mono" value={descr} onChange={e => setDescr(e.target.value)} spellCheck={false} />}</Field>
        </div>
      )}
      result={out && result && (
        <div className="flex flex-col gap-3 rounded-lg border border-line bg-panel px-3.5 py-3" aria-live="polite">
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <span className="font-semibold">{out.profile}</span>
            {out.fallback && <span className="rounded bg-panel-2 px-1.5 text-xs leading-5 text-muted">{t('profileTry.fallback')}</span>}
            <ArrowRight size={13} aria-hidden className="text-dim" />
            <span>{w.deviceKind(out.host ? 'host' : out.kind)}</span>
            {!out.host && <span className={cx('rounded px-1.5 text-xs leading-5', out.subtype ? 'bg-accent-soft text-accent-text' : 'bg-panel-2 text-muted')}>{out.subtype ? w.subtype(out.subtype) : t('profileTry.byBridge')}</span>}
          </div>
          <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1 text-[13px] leading-5">
            {out.oid_prefix && <><dt className="text-muted">{t('profileTry.oid')}</dt><dd className="m-0 break-all font-mono text-xs leading-5"><mark className="rounded-sm bg-accent-soft px-0.5 text-accent-text">{out.oid_prefix}</mark>{(result.input.sys_object_id ?? '').replace(/^\./, '').slice(out.oid_prefix.replace(/^\./, '').length)}</dd></>}
            {out.descr_keyword && <><dt className="text-muted">{t('profileTry.descr')}</dt><dd className="m-0 break-words font-mono text-xs leading-5"><Marked text={result.input.sys_descr ?? ''} word={out.descr_keyword} /></dd></>}
            {out.subtype_by && <><dt className="text-muted">{t('profileTry.subtypeBy')}</dt><dd className="m-0 text-xs leading-5">{t(`profileTry.by.${out.subtype_by}`, { word: out.subtype_keyword })}</dd></>}
          </dl>
          {others.length > 0 && (
            <div className="flex items-start gap-2 text-xs text-muted">
              <AlertTriangle size={13} aria-hidden className="mt-0.5 shrink-0 text-warn" />
              <span>{t('profileTry.alsoMatched', { names: others.map(c => c.profile).join(t('try.separator')) })}</span>
            </div>
          )}
        </div>
      )}
    />
  );
}
