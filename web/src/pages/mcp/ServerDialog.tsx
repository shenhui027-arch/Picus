import { Minus, Plus } from 'lucide-react';
import { useId, useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Badge, Button, Dialog, DialogContent, DialogFooter, Field, InfoTip, Input, Switch, Tabs, TabsList, TabsTrigger, Textarea } from '../../ui';
import { useConnectServer, useCreateServer, useUpdateServer, type McpServer, type Transport } from './api';
import { IconButton } from './parts';

interface Pair {
  id: number;
  key: string;
  value: string;
}

/** Editable key/value rows for credentials. Stored values are never shown, so rows always start empty. */
function PairList({ label, keyLabel, keyPlaceholder, valueLabel, pairs, onChange, disabled }: {
  label: string; keyLabel: string; keyPlaceholder?: string; valueLabel: string; pairs: Pair[]; onChange: (pairs: Pair[]) => void; disabled: boolean;
}) {
  const { t } = useTranslation('mcp', { keyPrefix: 'dialog' });
  const nextID = useRef(1);
  const set = (id: number, patch: Partial<Pair>) => onChange(pairs.map(pair => (pair.id === id ? { ...pair, ...patch } : pair)));
  return (
    <fieldset className="flex flex-col gap-1.5 disabled:opacity-60" disabled={disabled}>
      <legend className="mb-1.5 text-[13px] font-medium">{label}</legend>
      {pairs.map(pair => (
        <div key={pair.id} className="flex items-center gap-2">
          <Input
            aria-label={keyLabel} autoComplete="off" value={pair.key} onChange={event => set(pair.id, { key: event.target.value })}
            placeholder={keyPlaceholder ?? keyLabel} className="flex-[2_1_0] font-mono"
          />
          <Input
            aria-label={valueLabel} type="password" autoComplete="off" value={pair.value} onChange={event => set(pair.id, { value: event.target.value })}
            placeholder={valueLabel} className="flex-[3_1_0]"
          />
          <IconButton label={t('removeRow')} onClick={() => onChange(pairs.length === 1 ? [{ ...pair, key: '', value: '' }] : pairs.filter(item => item.id !== pair.id))}>
            <Minus size={15} aria-hidden />
          </IconButton>
        </div>
      ))}
      <div>
        <Button size="sm" variant="ghost" aria-label={t('addRowNamed', { name: label })} onClick={() => onChange([...pairs, { id: nextID.current++, key: '', value: '' }])} className="-ml-2">
          <Plus size={14} aria-hidden />{t('addRow')}
        </Button>
      </div>
    </fieldset>
  );
}

const toRecord = (pairs: Pair[]) => Object.fromEntries(pairs.filter(pair => pair.key.trim() !== '').map(pair => [pair.key.trim(), pair.value]));

/** HTTP or a local process. */
function TransportPicker({ value, stdioAllowed, onChange }: { value: Transport; stdioAllowed: boolean; onChange: (transport: Transport) => void }) {
  const { t } = useTranslation('mcp');
  return (
    <div className="flex flex-col gap-1">
      <span className="text-[13px] font-medium">{t('dialog.transport')}</span>
      <div className="flex items-center gap-1.5">
        <Tabs value={value} onValueChange={transport => onChange(transport as Transport)}>
          <TabsList aria-label={t('dialog.transport')}>
            <TabsTrigger value="http">{t('transport.http')}</TabsTrigger>
            <TabsTrigger value="stdio" disabled={!stdioAllowed && value !== 'stdio'}>{t('transport.stdio')}</TabsTrigger>
          </TabsList>
        </Tabs>
        {!stdioAllowed && <InfoTip>{t('dialog.stdioOff', { env: 'features.mcp_allow_stdio: true' })}</InfoTip>}
      </div>
    </div>
  );
}

/** Adds an MCP service, or edits one; after saving it connects once and shows how that went. */
export function ServerDialog({ open, server, stdioAllowed, onDone }: { open: boolean; server?: McpServer; stdioAllowed: boolean; onDone: () => void }) {
  const { t } = useTranslation('mcp');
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
  const enabledID = useId();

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
          onError: error => setConnectError(error instanceof ApiError ? error.message : t('dialog.connectNotDone')),
        });
      },
    });
  }

  if (saved) {
    const finished = !connect.isPending;
    const ok = saved.status === 'connected' && !connectError;
    return (
      <Dialog open={open} onOpenChange={next => { if (!next) onDone(); }}>
        <DialogContent size="md" title={server ? t('dialog.savedEdit', { name: saved.name }) : t('dialog.savedAdd', { name: saved.name })}>
          <div className="flex flex-col gap-2" role="status">
            {!finished && <p className="text-[13px] text-muted">{t('dialog.connecting')}</p>}
            {finished && ok && (
              <p className="ui-reveal flex items-center gap-2 text-[13px]"><Badge tone="ok">{t('status.connected')}</Badge><span className="text-muted">{t('dialog.connectedTools', { count: saved.tool_count })}</span></p>
            )}
            {finished && !ok && (
              <div className="ui-reveal flex flex-col gap-2">
                <p className="flex items-center gap-2 text-[13px]"><Badge tone="bad">{t('status.failed')}</Badge><span className="text-muted">{t('dialog.connectFailedNote')}</span></p>
                <p className="break-words rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs leading-5 text-bad-text">{connectError || saved.last_error || t('dialog.connectNoReason')}</p>
              </div>
            )}
          </div>
          <DialogFooter><Button variant="primary" onClick={onDone} disabled={!finished}>{t('dialog.finish')}</Button></DialogFooter>
        </DialogContent>
      </Dialog>
    );
  }

  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onDone(); }}>
      <DialogContent
        size="lg" title={server ? t('dialog.edit', { name: server.name }) : t('addServer')}
        onOpenAutoFocus={event => {
          const field = (event.currentTarget as HTMLElement).querySelector<HTMLElement>('[data-autofocus]');
          if (!field) return;
          event.preventDefault();
          field.focus();
        }}
      >
        <form id={formID} onSubmit={submit} className="flex flex-col gap-4 pt-1">
          <Field label={t('dialog.name')}>
            {control => <Input {...control} required data-autofocus value={name} onChange={event => setName(event.target.value)} />}
          </Field>
          <TransportPicker value={transport} stdioAllowed={stdioAllowed} onChange={setTransport} />
          {transport === 'http' ? (
            <>
              <Field label={t('dialog.address')} hint={t('dialog.trustNote')}>
                {control => <Input {...control} type="text" required autoComplete="off" value={url} onChange={event => setUrl(event.target.value)} placeholder="https://…/mcp" className="font-mono" />}
              </Field>
              <PairList label={t('dialog.headers')} keyLabel={t('dialog.headerName')} keyPlaceholder="Authorization" valueLabel={t('dialog.headerValue')} pairs={headers} onChange={setHeaders} disabled={clear} />
            </>
          ) : (
            <>
              <Field label={t('dialog.command')}>
                {control => <Input {...control} required autoComplete="off" value={command} onChange={event => setCommand(event.target.value)} className="font-mono" />}
              </Field>
              <Field label={t('dialog.args')}>
                {control => <Textarea {...control} rows={3} placeholder={t('dialog.argsPlaceholder')} value={args} onChange={event => setArgs(event.target.value)} className="font-mono" />}
              </Field>
              <PairList label={t('dialog.env')} keyLabel={t('dialog.envName')} valueLabel={t('dialog.envValue')} pairs={env} onChange={setEnv} disabled={clear} />
            </>
          )}
          {keeps && (
            <div className="-mt-2 flex flex-col gap-1.5">
              <p className="text-xs text-dim">{t('dialog.credentialsKeep')}</p>
              <label className="inline-flex items-center gap-2 text-[13px]">
                <input type="checkbox" checked={clear} onChange={event => setClear(event.target.checked)} className="accent-accent" />{t('dialog.clearCredentials')}
              </label>
            </div>
          )}
          {mutation.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{mutation.error.message}</p>}
        </form>
        <DialogFooter>
          <div className="mr-auto flex items-center gap-2 text-[13px]">
            <Switch id={enabledID} checked={enabled} onCheckedChange={setEnabled} />
            <label htmlFor={enabledID}>{t('dialog.enabled')}</label>
          </div>
          <Button onClick={onDone}>{t('cancel')}</Button>
          <Button type="submit" form={formID} variant="primary" disabled={mutation.isPending}>{mutation.isPending ? t('dialog.saving') : t('dialog.save')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
