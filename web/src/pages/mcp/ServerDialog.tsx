import type { TFunction } from 'i18next';
import { Minus, Plus } from 'lucide-react';
import { useId, useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Badge, Button, Dialog, DialogContent, DialogFooter, Field, IconButton, InfoTip, Input, Segmented, Switch, Textarea } from '../../ui';
import { useConnectServer, useCreateServer, useUpdateServer, type McpServer, type Transport } from './api';

interface Pair {
  id: number;
  key: string;
  value: string;
}

const maxNameRunes = 60;
const maxArgs = 32;
const maxEntries = 20;
const maxValueBytes = 4096;
const headerNamePattern = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;
const envNamePattern = /^[A-Za-z_][A-Za-z0-9_]*$/;
const reservedHeaders = new Set([
  'host', 'content-length', 'content-type', 'accept', 'transfer-encoding', 'connection', 'mcp-session-id', 'mcp-protocol-version',
]);
const byteLength = (text: string) => new TextEncoder().encode(text).length;

/** Editable key/value rows for credentials. Stored values are never shown, so rows always start empty. */
function PairList({ label, keyLabel, keyPlaceholder, valueLabel, pairs, invalidIDs, error, onChange, disabled }: {
  label: string; keyLabel: string; keyPlaceholder?: string; valueLabel: string; pairs: Pair[];
  invalidIDs?: ReadonlySet<number>; error?: string; onChange: (pairs: Pair[]) => void; disabled: boolean;
}) {
  const { t } = useTranslation('mcp', { keyPrefix: 'dialog' });
  const nextID = useRef(1);
  const set = (id: number, patch: Partial<Pair>) => onChange(pairs.map(pair => (pair.id === id ? { ...pair, ...patch } : pair)));
  return (
    <fieldset className="m-0 flex flex-col gap-1.5 border-0 p-0 disabled:opacity-60" disabled={disabled}>
      <legend className="mb-1.5 p-0 text-[13px] font-medium">{label}</legend>
      {pairs.map(pair => {
        const bad = !disabled && invalidIDs?.has(pair.id);
        return (
          <div key={pair.id} className="flex items-center gap-2">
            <Input
              aria-label={keyLabel} aria-invalid={bad || undefined} autoComplete="off" value={pair.key}
              onChange={event => set(pair.id, { key: event.target.value })}
              placeholder={keyPlaceholder ?? keyLabel} className={`flex-1 font-mono sm:flex-[2_1_0] ${bad && !pair.key.trim() ? 'border-bad' : ''}`}
            />
            <Input
              aria-label={valueLabel} aria-invalid={bad || undefined} type="password" autoComplete="off" value={pair.value}
              onChange={event => set(pair.id, { value: event.target.value })}
              placeholder={valueLabel} className={`flex-1 sm:flex-[3_1_0] ${bad && !pair.value ? 'border-bad' : ''}`}
            />
            <IconButton label={t('removeRow')} onClick={() => onChange(pairs.length === 1 ? [{ ...pair, key: '', value: '' }] : pairs.filter(item => item.id !== pair.id))}>
              <Minus size={15} aria-hidden />
            </IconButton>
          </div>
        );
      })}
      {!disabled && error && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{error}</p>}
      <div>
        <Button size="sm" variant="ghost" aria-label={t('addRowNamed', { name: label })} onClick={() => onChange([...pairs, { id: nextID.current++, key: '', value: '' }])} className="-ml-2">
          <Plus size={14} aria-hidden />{t('addRow')}
        </Button>
      </div>
    </fieldset>
  );
}

function validatePairs(pairs: Pair[], transport: Transport, t: TFunction<'mcp'>): { record: Record<string, string>; error?: string; badIDs: Set<number> } {
  const filled = pairs.filter(pair => pair.key.trim() !== '' || pair.value !== '');
  const badIDs = new Set<number>();
  if (filled.length > maxEntries) return { record: {}, error: t('dialog.tooManyPairs'), badIDs };
  const seen = new Set<string>();
  const record: Record<string, string> = {};
  for (const pair of filled) {
    const key = pair.key.trim();
    if (!key || pair.value === '') {
      badIDs.add(pair.id);
      return { record: {}, error: t('dialog.pairIncomplete'), badIDs };
    }
    const normalized = transport === 'http' ? key.toLowerCase() : key;
    if (seen.has(normalized)) {
      badIDs.add(pair.id);
      return { record: {}, error: t('dialog.pairDuplicate', { name: key }), badIDs };
    }
    seen.add(normalized);
    if (transport === 'http') {
      if (reservedHeaders.has(normalized)) {
        badIDs.add(pair.id);
        return { record: {}, error: t('dialog.reservedHeader', { name: key }), badIDs };
      }
      if (!headerNamePattern.test(key)) {
        badIDs.add(pair.id);
        return { record: {}, error: t('dialog.badHeaderName', { name: key }), badIDs };
      }
    } else if (!envNamePattern.test(key)) {
      badIDs.add(pair.id);
      return { record: {}, error: t('dialog.badEnvName', { name: key }), badIDs };
    }
    if (byteLength(pair.value) > maxValueBytes || /[\x00\r\n]/.test(pair.value)) {
      badIDs.add(pair.id);
      return { record: {}, error: t('dialog.badPairValue', { name: key }), badIDs };
    }
    record[key] = pair.value;
  }
  return { record, badIDs };
}

function validateHttpUrl(raw: string, t: TFunction<'mcp'>): string | undefined {
  const trimmed = raw.trim();
  if (!trimmed || byteLength(trimmed) > 2048) return t('dialog.badUrl');
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return t('dialog.badUrl');
  }
  if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || !parsed.host) return t('dialog.badUrl');
  if (parsed.username || parsed.password) return t('dialog.urlHasUser');
  return undefined;
}

/** HTTP or a local process. */
function TransportPicker({ value, stdioAllowed, onChange }: { value: Transport; stdioAllowed: boolean; onChange: (transport: Transport) => void }) {
  const { t } = useTranslation('mcp');
  return (
    <div className="flex flex-col gap-1">
      <span className="text-[13px] font-medium">{t('dialog.transport')}</span>
      <div className="flex items-center gap-1.5">
        <Segmented<Transport>
          value={value}
          onChange={next => {
            if (next === 'stdio' && !stdioAllowed) return;
            onChange(next);
          }}
          label={t('dialog.transport')}
          options={[
            { value: 'http', label: t('transport.http') },
            {
              value: 'stdio',
              label: <span className={!stdioAllowed && value !== 'stdio' ? 'opacity-45' : undefined}>{t('transport.stdio')}</span>,
            },
          ]}
        />
        {!stdioAllowed && <InfoTip>{t('dialog.stdioOff', { env: 'features.mcp_allow_stdio: true' })}</InfoTip>}
      </div>
    </div>
  );
}

/** Adds an MCP service, or edits one; after saving it connects once and shows how that went. */
export function ServerDialog({ open, server, stdioAllowed, onSaved, onDone }: {
  open: boolean; server?: McpServer; stdioAllowed: boolean; onSaved?: (id: number) => void; onDone: () => void;
}) {
  const { t } = useTranslation('mcp');
  const create = useCreateServer();
  const update = useUpdateServer(server?.id ?? 0);
  const connect = useConnectServer();
  const mutation = server ? update : create;
  const formID = useId();
  const enabledID = useId();
  const clearID = useId();
  const [name, setName] = useState(server?.name ?? '');
  const [transport, setTransport] = useState<Transport>(server?.transport ?? 'http');
  const [url, setUrl] = useState(server?.url ?? '');
  const [command, setCommand] = useState(server?.command ?? '');
  const [args, setArgs] = useState((server?.args ?? []).join('\n'));
  const [headers, setHeaders] = useState<Pair[]>([{ id: 0, key: '', value: '' }]);
  const [env, setEnv] = useState<Pair[]>([{ id: 0, key: '', value: '' }]);
  const [clear, setClear] = useState(false);
  const [enabled, setEnabled] = useState(server?.enabled ?? true);
  const [tried, setTried] = useState(false);
  const [saved, setSaved] = useState<McpServer | null>(null);
  const [connectError, setConnectError] = useState('');
  const keeps = !!server?.has_credentials;

  const trimmedName = name.trim();
  const nameLen = Array.from(trimmedName).length;
  const nameError = nameLen < 1 || nameLen > maxNameRunes ? t('dialog.badName') : undefined;
  const urlError = transport === 'http' ? validateHttpUrl(url, t) : undefined;
  const trimmedCommand = command.trim();
  const commandError = transport === 'stdio' && (!trimmedCommand || byteLength(trimmedCommand) > 1024) ? t('dialog.badCommand') : undefined;
  const parsedArgs = transport === 'stdio' ? args.split('\n').map(line => line.trim()).filter(Boolean) : [];
  const argsError = transport === 'stdio' && parsedArgs.length > maxArgs ? t('dialog.tooManyArgs') : undefined;
  const pairCheck = clear
    ? { record: {} as Record<string, string>, error: undefined, badIDs: new Set<number>() }
    : validatePairs(transport === 'http' ? headers : env, transport, t);

  function submit(event: FormEvent) {
    event.preventDefault();
    setTried(true);
    if (nameError || urlError || commandError || argsError || pairCheck.error) return;
    // No filled row means "keep what is stored" (the field is left out); clearing is its own flag.
    const credentials = !clear && Object.keys(pairCheck.record).length > 0 ? pairCheck.record : undefined;
    const body = {
      name: trimmedName,
      transport,
      url: transport === 'http' ? url.trim() : '',
      command: transport === 'stdio' ? trimmedCommand : '',
      args: parsedArgs,
      ...(transport === 'http' ? { headers: credentials } : { env: credentials }),
      ...(clear ? { clear_credentials: true } : {}),
      enabled,
    };
    mutation.mutate(body, {
      onSuccess: result => {
        onSaved?.(result.id);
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
      <DialogContent size="lg" align="top" title={server ? t('dialog.edit', { name: server.name }) : t('addServer')}>
        <form id={formID} onSubmit={submit} noValidate className="flex flex-col gap-4 pt-1">
          <Field label={t('dialog.name')} error={tried ? nameError : undefined}>
            {control => <Input {...control} data-autofocus maxLength={maxNameRunes} value={name} onChange={event => setName(event.target.value)} />}
          </Field>
          <TransportPicker value={transport} stdioAllowed={stdioAllowed} onChange={setTransport} />
          {transport === 'http' ? (
            <>
              <Field label={t('dialog.address')} hint={t('dialog.trustNote')} error={tried ? urlError : undefined}>
                {control => <Input {...control} type="text" autoComplete="off" value={url} onChange={event => setUrl(event.target.value)} placeholder="https://…/mcp" className="font-mono" />}
              </Field>
              <PairList
                label={t('dialog.headers')} keyLabel={t('dialog.headerName')} keyPlaceholder="Authorization" valueLabel={t('dialog.headerValue')}
                pairs={headers} invalidIDs={tried ? pairCheck.badIDs : undefined} error={tried ? pairCheck.error : undefined}
                onChange={setHeaders} disabled={clear}
              />
            </>
          ) : (
            <>
              <Field label={t('dialog.command')} error={tried ? commandError : undefined}>
                {control => <Input {...control} autoComplete="off" value={command} onChange={event => setCommand(event.target.value)} className="font-mono" />}
              </Field>
              <Field label={t('dialog.args')} error={tried ? argsError : undefined}>
                {control => <Textarea {...control} rows={3} placeholder={t('dialog.argsPlaceholder')} value={args} onChange={event => setArgs(event.target.value)} className="font-mono" />}
              </Field>
              <PairList
                label={t('dialog.env')} keyLabel={t('dialog.envName')} valueLabel={t('dialog.envValue')}
                pairs={env} invalidIDs={tried ? pairCheck.badIDs : undefined} error={tried ? pairCheck.error : undefined}
                onChange={setEnv} disabled={clear}
              />
            </>
          )}
          {keeps && (
            <div className="-mt-2 flex flex-col gap-2">
              <p className="m-0 text-xs text-dim">{t('dialog.credentialsKeep')}</p>
              <div className="flex items-center gap-2 text-[13px]">
                <Switch id={clearID} checked={clear} onCheckedChange={setClear} />
                <label htmlFor={clearID} className="cursor-pointer select-none">{t('dialog.clearCredentials')}</label>
              </div>
            </div>
          )}
          {mutation.isError && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{mutation.error.message}</p>}
        </form>
        <DialogFooter>
          <div className="mr-auto flex items-center gap-2 text-[13px]">
            <Switch id={enabledID} checked={enabled} onCheckedChange={setEnabled} />
            <label htmlFor={enabledID} className="cursor-pointer select-none">{t('dialog.enabled')}</label>
          </div>
          <Button onClick={onDone}>{t('cancel')}</Button>
          <Button type="submit" form={formID} variant="primary" disabled={mutation.isPending}>{mutation.isPending ? t('dialog.saving') : t('dialog.save')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
