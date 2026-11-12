import { Minus, Plus } from 'lucide-react';
import { useId, useRef, useState, type FormEvent } from 'react';
import { ApiError } from '../../lib/api';
import { Button, StatusPill } from '../../ui';
import { useConnectServer, useCreateServer, useUpdateServer, type McpServer, type Transport } from './api';
import { Dialog, Field, IconButton, InfoTip, Switch, ease, inputClass } from './parts';
import { s } from './strings';

interface Pair {
  id: number;
  key: string;
  value: string;
}

/** Editable key/value rows for credentials. Stored values are never shown, so rows always start empty. */
function PairList({ label, keyLabel, keyPlaceholder, valueLabel, pairs, onChange, disabled }: {
  label: string; keyLabel: string; keyPlaceholder?: string; valueLabel: string; pairs: Pair[]; onChange: (pairs: Pair[]) => void; disabled: boolean;
}) {
  const nextID = useRef(1);
  const set = (id: number, patch: Partial<Pair>) => onChange(pairs.map(pair => (pair.id === id ? { ...pair, ...patch } : pair)));
  return (
    <fieldset className="flex flex-col gap-1.5 disabled:opacity-60" disabled={disabled}>
      <legend className="mb-1.5 text-[13px] font-medium text-muted">{label}</legend>
      {pairs.map(pair => (
        <div key={pair.id} className="flex items-center gap-2">
          <input
            aria-label={keyLabel} autoComplete="off" value={pair.key} onChange={event => set(pair.id, { key: event.target.value })}
            placeholder={keyPlaceholder ?? keyLabel} className={`${inputClass} flex-[2_1_0] font-mono text-xs`}
          />
          <input
            aria-label={valueLabel} type="password" autoComplete="off" value={pair.value} onChange={event => set(pair.id, { value: event.target.value })}
            placeholder={valueLabel} className={`${inputClass} flex-[3_1_0]`}
          />
          <IconButton label={s.removeRow} onClick={() => onChange(pairs.length === 1 ? [{ ...pair, key: '', value: '' }] : pairs.filter(item => item.id !== pair.id))}>
            <Minus size={15} aria-hidden />
          </IconButton>
        </div>
      ))}
      <div>
        <Button size="sm" variant="ghost" aria-label={s.addRowLabel(label)} onClick={() => onChange([...pairs, { id: nextID.current++, key: '', value: '' }])} className="-ml-2">
          <Plus size={14} aria-hidden />{s.addRow}
        </Button>
      </div>
    </fieldset>
  );
}

const toRecord = (pairs: Pair[]) => Object.fromEntries(pairs.filter(pair => pair.key.trim() !== '').map(pair => [pair.key.trim(), pair.value]));

/** HTTP or a local process, as one segmented control. */
function TransportPicker({ value, stdioAllowed, onChange }: { value: Transport; stdioAllowed: boolean; onChange: (transport: Transport) => void }) {
  const option = (transport: Transport, label: string, disabled: boolean) => (
    <label className={`relative flex h-7 flex-1 cursor-pointer items-center justify-center rounded-md px-3 text-[13px] font-medium transition-[background-color,color] ${ease}
      has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-accent-fg ${value === transport ? 'bg-panel-2 text-fg shadow-sm' : 'text-muted hover:text-fg'} ${disabled ? 'cursor-not-allowed opacity-50' : ''}`}
    >
      <input type="radio" name="transport" className="sr-only" checked={value === transport} disabled={disabled} onChange={() => onChange(transport)} />
      {label}
    </label>
  );
  return (
    <fieldset className="flex flex-col gap-1.5">
      <legend className="mb-1.5 text-[13px] font-medium text-muted">{s.transport}</legend>
      <div className="flex items-center gap-1.5">
        <div className="flex w-[260px] rounded-lg border border-line-strong bg-bg p-0.5">
          {option('http', s.transportHttp, false)}
          {option('stdio', s.transportStdio, !stdioAllowed && value !== 'stdio')}
        </div>
        {!stdioAllowed && <InfoTip label={s.stdioOffLabel}>{s.stdioOff(s.stdioEnv)}</InfoTip>}
      </div>
    </fieldset>
  );
}

/** Adds an MCP service, or edits one; after saving it connects once and shows how that went. */
export function ServerDialog({ open, server, stdioAllowed, onDone }: { open: boolean; server?: McpServer; stdioAllowed: boolean; onDone: () => void }) {
  const create = useCreateServer();
  const update = useUpdateServer(server?.id ?? 0);
  const connect = useConnectServer();
  const mutation = server ? update : create;
  const formID = useId();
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
      <Dialog
        open={open} title={server ? s.savedEdit(saved.name) : s.savedAdd(saved.name)} onClose={onDone} width="w-[480px]"
        footer={<Button variant="primary" className="ml-auto" onClick={onDone} disabled={!finished}>{s.finish}</Button>}
      >
        <div className="flex flex-col gap-2 px-5 py-4" role="status">
          {!finished && <p className="text-[13px] text-muted">{s.connecting}</p>}
          {finished && ok && (
            <p className="flex items-center gap-2 text-[13px]"><StatusPill tone="ok">{s.statusConnected}</StatusPill><span className="text-muted">{s.connectedTools(saved.tool_count)}</span></p>
          )}
          {finished && !ok && (
            <>
              <p className="flex items-center gap-2 text-[13px]"><StatusPill tone="bad">{s.statusFailed}</StatusPill><span className="text-muted">{s.connectFailedNote}</span></p>
              <p className="break-words rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs leading-5 text-bad-text">{connectError || saved.last_error || s.connectNoReason}</p>
            </>
          )}
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog
      open={open} title={server ? s.dialogEdit(server.name) : s.dialogAdd} onClose={onDone} width="w-[600px]"
      footer={(
        <>
          <label className="flex items-center gap-2 text-[13px]">
            <Switch checked={enabled} onChange={setEnabled} label={s.enabledSwitch} />
            {s.enabledSwitch}
          </label>
          <div className="ml-auto flex gap-2">
            <Button onClick={onDone}>{s.cancel}</Button>
            <Button type="submit" form={formID} variant="primary" disabled={mutation.isPending} className="active:scale-[0.97]">{mutation.isPending ? s.saving : s.save}</Button>
          </div>
        </>
      )}
    >
      <form id={formID} onSubmit={submit} className="flex flex-col gap-4 px-5 py-4">
        <Field label={s.name}>
          {props => <input {...props} required data-autofocus value={name} onChange={event => setName(event.target.value)} className={inputClass} />}
        </Field>
        <TransportPicker value={transport} stdioAllowed={stdioAllowed} onChange={setTransport} />
        {transport === 'http' ? (
          <>
            <Field label={s.address}>
              {props => (
                <>
                  <input {...props} type="text" required autoComplete="off" value={url} onChange={event => setUrl(event.target.value)} placeholder={s.urlPlaceholder} className={`${inputClass} font-mono text-xs`} />
                  <p className="text-xs leading-5 text-dim">{s.trustNote}</p>
                </>
              )}
            </Field>
            <PairList label={s.headers} keyLabel={s.headerName} keyPlaceholder={s.headerPlaceholder} valueLabel={s.headerValue} pairs={headers} onChange={setHeaders} disabled={clear} />
          </>
        ) : (
          <>
            <Field label={s.commandLabel}>
              {props => <input {...props} required autoComplete="off" value={command} onChange={event => setCommand(event.target.value)} className={`${inputClass} font-mono text-xs`} />}
            </Field>
            <Field label={s.args}>
              {props => (
                <textarea {...props} rows={3} placeholder={s.argsPlaceholder} value={args} onChange={event => setArgs(event.target.value)} className={`${inputClass} h-auto py-1.5 font-mono text-xs leading-5`} />
              )}
            </Field>
            <PairList label={s.env} keyLabel={s.envName} valueLabel={s.envValue} pairs={env} onChange={setEnv} disabled={clear} />
          </>
        )}
        {keeps && (
          <div className="-mt-2 flex flex-col gap-1.5">
            <p className="text-xs text-dim">{s.credentialsKeep}</p>
            <label className="inline-flex items-center gap-2 text-[13px]">
              <input type="checkbox" checked={clear} onChange={event => setClear(event.target.checked)} className="accent-accent" />{s.clearCredentials}
            </label>
          </div>
        )}
        {mutation.isError && <p role="alert" className="text-[13px] text-bad">{mutation.error.message}</p>}
      </form>
    </Dialog>
  );
}
