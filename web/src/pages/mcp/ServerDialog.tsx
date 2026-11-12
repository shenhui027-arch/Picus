import { useRef, useState, type FormEvent } from 'react';
import { ApiError } from '../../lib/api';
import { Button, StatusPill } from '../../ui';
import { useConnectServer, useCreateServer, useUpdateServer, type McpServer, type Transport } from './api';
import { Dialog, Field, inputClass } from './parts';
import { s } from './strings';

interface Pair {
  id: number;
  key: string;
  value: string;
}

/** Editable key/value rows for credentials. Stored values are never shown, so rows always start empty. */
function PairList({ label, keyLabel, valueLabel, pairs, onChange, disabled }: {
  label: string; keyLabel: string; valueLabel: string; pairs: Pair[]; onChange: (pairs: Pair[]) => void; disabled: boolean;
}) {
  const nextID = useRef(1);
  const set = (id: number, patch: Partial<Pair>) => onChange(pairs.map(pair => (pair.id === id ? { ...pair, ...patch } : pair)));
  return (
    <fieldset className="flex flex-col gap-1.5" disabled={disabled}>
      <legend className="mb-1 text-[13px] font-medium">{label}</legend>
      {pairs.map(pair => (
        <div key={pair.id} className="flex items-center gap-2">
          <input
            aria-label={keyLabel} autoComplete="off" value={pair.key} onChange={event => set(pair.id, { key: event.target.value })}
            placeholder={keyLabel} className={`${inputClass} flex-[1_1_0] font-mono text-xs`}
          />
          <input
            aria-label={valueLabel} type="password" autoComplete="off" value={pair.value} onChange={event => set(pair.id, { value: event.target.value })}
            placeholder={valueLabel} className={`${inputClass} flex-[2_1_0]`}
          />
          <Button size="sm" variant="ghost" aria-label={s.removeRow} onClick={() => onChange(pairs.length === 1 ? [{ ...pair, key: '', value: '' }] : pairs.filter(item => item.id !== pair.id))}>{s.removeRowText}</Button>
        </div>
      ))}
      <div>
        <Button size="sm" variant="ghost" aria-label={s.addRowLabel(label)} onClick={() => onChange([...pairs, { id: nextID.current++, key: '', value: '' }])}>{s.addRow}</Button>
      </div>
    </fieldset>
  );
}

const toRecord = (pairs: Pair[]) => Object.fromEntries(pairs.filter(pair => pair.key.trim() !== '').map(pair => [pair.key.trim(), pair.value]));

/** Adds an MCP service, or edits one; after saving it connects once and shows how that went. */
export function ServerDialog({ server, stdioAllowed, onDone }: { server?: McpServer; stdioAllowed: boolean; onDone: () => void }) {
  const create = useCreateServer();
  const update = useUpdateServer(server?.id ?? 0);
  const connect = useConnectServer();
  const mutation = server ? update : create;
  const [name, setName] = useState(server?.name ?? '');
  const [transport, setTransport] = useState<Transport>(server?.transport ?? 'http');
  const [url, setUrl] = useState(server?.url ?? '');
  const [command, setCommand] = useState(server?.command ?? '');
  const [args, setArgs] = useState((server?.args ?? []).join('\n'));
  const [headers, setHeaders] = useState<Pair[]>([{ id: 0, key: '', value: '' }]);
  const [env, setEnv] = useState<Pair[]>([{ id: 0, key: '', value: '' }]);
  const [clear, setClear] = useState(false);
  const [enabled, setEnabled] = useState(server?.enabled ?? true);
  const [saved, setSaved] = useState<McpServer | null>(null);
  const [connectError, setConnectError] = useState('');
  const keeps = !!server?.has_credentials;
  const stdioBlocked = !stdioAllowed && transport !== 'stdio';

  function submit(event: FormEvent) {
    event.preventDefault();
    const pairs = transport === 'http' ? headers : env;
    // No filled row means "keep what is stored" (the field is left out); clearing is its own flag.
    const record = toRecord(pairs);
    const credentials = !clear && Object.keys(record).length > 0 ? record : undefined;
    const body = {
      name: name.trim(),
      transport,
      url: transport === 'http' ? url.trim() : '',
      command: transport === 'stdio' ? command.trim() : '',
      args: transport === 'stdio' ? args.split('\n').map(line => line.trim()).filter(Boolean) : [],
      ...(transport === 'http' ? { headers: credentials } : { env: credentials }),
      ...(clear ? { clear_credentials: true } : {}),
      enabled,
    };
    mutation.mutate(body, {
      onSuccess: result => {
        setSaved(result);
        // A failed connection is not a failed save: the service is stored, and the result is shown below.
        connect.mutate(result.id, {
          onSuccess: connected => setSaved(connected),
          onError: error => setConnectError(error instanceof ApiError ? error.message : s.connectNotDone),
        });
      },
    });
  }

  if (saved) {
    const finished = !connect.isPending;
    const ok = saved.status === 'connected' && !connectError;
    return (
      <Dialog title={server ? s.savedEdit(saved.name) : s.savedAdd(saved.name)} onClose={onDone}>
        <div className="flex flex-col gap-3 px-4 py-3.5" role="status">
          <p className="text-[13px]">{s.saveDone}</p>
          {!finished && <p className="text-[13px] text-muted">{s.connecting}</p>}
          {finished && ok && <p className="text-[13px]"><StatusPill tone="ok">{s.statusConnected}</StatusPill> <span className="ml-1 text-muted">{s.connectedTools(saved.tool_count)}</span></p>}
          {finished && !ok && (
            <div className="flex flex-col gap-1">
              <p className="text-[13px]"><StatusPill tone="bad">{s.statusFailed}</StatusPill> <span className="ml-1 text-muted">{s.connectFailedNote}</span></p>
              <p className="break-words text-xs text-bad-text">{connectError || saved.last_error || s.connectNoReason}</p>
            </div>
          )}
          <div><Button variant="primary" onClick={onDone} disabled={!finished}>{s.finish}</Button></div>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog title={server ? s.dialogEdit(server.name) : s.dialogAdd} onClose={onDone} wide>
      <form onSubmit={submit} className="flex max-h-[calc(100vh-120px)] flex-col gap-3 overflow-y-auto px-4 py-3.5">
        <Field label={s.name} hint={s.nameHint}>
          {props => <input {...props} required value={name} onChange={event => setName(event.target.value)} className={inputClass} />}
        </Field>
        <fieldset className="flex flex-col gap-1">
          <legend className="mb-1 text-[13px] font-medium">{s.transport}</legend>
          <div className="flex flex-wrap gap-x-5 gap-y-1">
            <label className="inline-flex items-center gap-2 text-[13px]">
              <input type="radio" name="transport" checked={transport === 'http'} onChange={() => setTransport('http')} className="accent-accent" />{s.transportHttp}
            </label>
            <label className={`inline-flex items-center gap-2 text-[13px] ${stdioAllowed ? '' : 'opacity-60'}`}>
              <input type="radio" name="transport" disabled={stdioBlocked} checked={transport === 'stdio'} onChange={() => setTransport('stdio')} className="accent-accent" />{s.transportStdio}
            </label>
          </div>
          {!stdioAllowed && (
            <p className="text-xs text-dim">{s.stdioOff1}<code className="font-mono">{s.stdioEnv}</code>{s.stdioOff2}</p>
          )}
        </fieldset>
        {transport === 'http' ? (
          <>
            <Field label={s.address}>
              {props => (
                <input {...props} type="text" required autoComplete="off" value={url} onChange={event => setUrl(event.target.value)} placeholder={s.urlPlaceholder} className={`${inputClass} font-mono text-xs`} />
              )}
            </Field>
            <p role="note" className="rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs leading-5">{s.trustNote}</p>
            <PairList label={s.headers} keyLabel={s.headerName} valueLabel={s.headerValue} pairs={headers} onChange={setHeaders} disabled={clear} />
          </>
        ) : (
          <>
            <Field label={s.commandLabel} hint={s.commandHint}>
              {props => <input {...props} required autoComplete="off" value={command} onChange={event => setCommand(event.target.value)} className={`${inputClass} font-mono text-xs`} />}
            </Field>
            <Field label={s.args} hint={s.argsHint}>
              {props => (
                <textarea {...props} rows={3} value={args} onChange={event => setArgs(event.target.value)} className="w-full rounded-lg border border-line-strong bg-bg px-2.5 py-1.5 font-mono text-xs text-fg" />
              )}
            </Field>
            <PairList label={s.env} keyLabel={s.envName} valueLabel={s.envValue} pairs={env} onChange={setEnv} disabled={clear} />
          </>
        )}
        <p className="text-xs text-dim">{keeps ? s.credentialsKeep : s.credentialsNew}</p>
        {keeps && (
          <label className="inline-flex items-center gap-2 text-[13px]">
            <input type="checkbox" checked={clear} onChange={event => setClear(event.target.checked)} className="accent-accent" />{s.clearCredentials}
          </label>
        )}
        <label className="inline-flex items-center gap-2 text-[13px]">
          <input type="checkbox" role="switch" checked={enabled} onChange={event => setEnabled(event.target.checked)} className="accent-accent" />{s.enabledSwitch}
        </label>
        {mutation.isError && <p role="alert" className="text-[13px] text-bad">{mutation.error.message}</p>}
        <div className="flex gap-2">
          <Button type="submit" variant="primary" disabled={mutation.isPending}>{mutation.isPending ? s.saving : s.save}</Button>
          <Button onClick={onDone}>{s.cancel}</Button>
        </div>
      </form>
    </Dialog>
  );
}
