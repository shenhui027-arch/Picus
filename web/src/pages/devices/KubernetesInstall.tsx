import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useMe, useSystemInfo } from '../../lib/session';
import { Button, InfoTip, Input, toast, WarningBanner } from '../../ui';
import { useCreateEnrollmentToken } from './api';
import { formatAt } from './format';

/** encodeURIComponent, plus the characters it leaves alone that a shell may still treat specially. */
const encode = (value: string) => encodeURIComponent(value).replace(/[!'()*]/g, char => `%${char.charCodeAt(0).toString(16).toUpperCase()}`);

/** Installing the Edge as a DaemonSet: one machine per node, enrolled with one multi-use token. */
export function KubernetesInstall() {
  const { t } = useTranslation('devices', { keyPrefix: 'edge.kube' });
  const { t: edge } = useTranslation('devices', { keyPrefix: 'edge' });
  const me = useMe();
  const info = useSystemInfo();
  const create = useCreateEnrollmentToken();
  const [image, setImage] = useState('');
  const [nodes, setNodes] = useState('20');
  const [socket, setSocket] = useState('');
  const [copyFailed, setCopyFailed] = useState(false);
  const isAdmin = me.data?.role === 'admin';
  // The token lives in the mutation result only: never in the URL, storage or logs.
  const issued = create.data;
  const origin = window.location.origin;
  const insecure = window.location.protocol === 'http:';
  const count = Number(nodes);
  const countOk = Number.isInteger(count) && count >= 1 && count <= 1000;
  const ready = image.trim() !== '';

  const query = `server=${encode(origin)}&image=${encode(image.trim() || t('imagePlaceholder'))}${socket.trim() ? `&container_socket=${encode(socket.trim())}` : ''}`;
  const command = [
    'kubectl create namespace picus-edge',
    `kubectl -n picus-edge create secret generic picus-edge-enroll --from-literal=token=${issued?.token ?? edge('tokenPlaceholder')}`,
    `kubectl apply -f "${origin}/api/v1/devices/edge/daemonset.yaml?${query}"`,
  ].join('\n');

  const copyCommand = async () => {
    try {
      await navigator.clipboard.writeText(command);
      setCopyFailed(false);
      toast({ title: edge('copied'), tone: 'ok' });
    } catch {
      setCopyFailed(true);
    }
  };
  const generate = () => {
    setCopyFailed(false);
    create.mutate({ uses: count, ttl_hours: 24 });
  };

  return (
    <div className="flex flex-col gap-3 px-4 py-3.5">
      {insecure && <WarningBanner title={edge('insecureTitle')}>{edge('insecureBody')}</WarningBanner>}
      <div className="grid grid-cols-[repeat(auto-fit,minmax(200px,1fr))] gap-3">
        <label className="flex flex-col gap-1 text-[13px]">
          <span className="font-medium">{t('image')}</span>
          <Input value={image} onChange={event => setImage(event.target.value)} placeholder={`registry.example.com/picus-edge:${info.data?.version ?? '<version>'}`} spellCheck={false} className="font-mono" />
        </label>
        <label className="flex flex-col gap-1 text-[13px]">
          <span className="font-medium">{t('nodes')}</span>
          <Input type="number" min={1} max={1000} value={nodes} onChange={event => setNodes(event.target.value)} aria-invalid={!countOk} className="tabular-nums" />
        </label>
        <label className="flex flex-col gap-1 text-[13px]">
          <span className="inline-flex items-center gap-1 font-medium">{t('socket')}<InfoTip>{t('socketHint')}</InfoTip></span>
          <Input value={socket} onChange={event => setSocket(event.target.value)} placeholder="/run/containerd/containerd.sock" spellCheck={false} className="font-mono" />
        </label>
      </div>
      <pre tabIndex={0} aria-label={t('commandLabel')} className="whitespace-pre-wrap break-all rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{command}</pre>
      {issued && (
        <p role="status" className="ui-reveal text-[13px] leading-5">{t('tokenNote', { count: issued.uses, time: formatAt(issued.expires_at, info.data?.site.timezone) })}</p>
      )}
      {copyFailed && <p role="alert" className="text-[13px] text-warn">{edge('copyFailed')}</p>}
      {create.isError && <p role="alert" className="text-[13px] text-bad">{create.error.message}</p>}
      {me.data && !isAdmin && <p className="text-[13px] text-muted">{edge('adminOnly')}</p>}
      {isAdmin && (
        <div className="flex flex-wrap gap-2">
          <Button variant="primary" disabled={create.isPending || !countOk} onClick={generate}>{create.isPending ? edge('generating') : issued ? edge('regenerate') : t('generate')}</Button>
          {issued && <Button disabled={!ready} onClick={() => void copyCommand()}>{edge('copy')}</Button>}
        </div>
      )}
    </div>
  );
}
