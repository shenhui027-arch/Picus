import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { download } from '../../lib/api';
import { useMe, useSystemInfo } from '../../lib/session';
import { Button, InfoTip, Input, Spinner, toast, WarningBanner } from '../../ui';
import { useRevokeEnrollmentToken, type useCreateEnrollmentToken } from './api';
import { Consequence } from './blocks';
import { formatAt } from './format';
import { kubernetesTokenTTLHours } from './kubernetesToken';

const command = [
  'kubectl create namespace picus-edge',
  'kubectl -n picus-edge create secret generic picus-edge-enroll --from-file=token=/dev/stdin',
  'kubectl apply -f picus-edge.yaml',
].join('\n');

/** Installing the Edge as a DaemonSet: one machine per node, enrolled with one multi-use token. */
export function KubernetesInstall({
  create,
  nodes,
  onNodesChange,
  socket,
  onSocketChange,
}: {
  create: ReturnType<typeof useCreateEnrollmentToken>;
  nodes: string;
  onNodesChange: (value: string) => void;
  socket: string;
  onSocketChange: (value: string) => void;
}) {
  const { t } = useTranslation('devices', { keyPrefix: 'edge.kube' });
  const { t: edge } = useTranslation('devices', { keyPrefix: 'edge' });
  const me = useMe();
  const info = useSystemInfo();
  const revoke = useRevokeEnrollmentToken();
  const [copyFailed, setCopyFailed] = useState(false);
  const [downloading, setDownloading] = useState(false);
  const [downloadError, setDownloadError] = useState<string | null>(null);
  const isAdmin = me.data?.role === 'admin';
  // The token lives in the mutation result only: never in the URL, storage or logs.
  const issued = create.data;
  const insecure = window.location.protocol === 'http:';
  const count = Number(nodes);
  const countOk = nodes.trim() !== '' && Number.isInteger(count) && count >= 1 && count <= 1000;

  const copy = async (text: string, done: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopyFailed(false);
      toast({ title: done, tone: 'ok' });
    } catch {
      setCopyFailed(true);
    }
  };
  const generate = async () => {
    setCopyFailed(false);
    // The previous token is withdrawn first; one that is already gone (used up, expired) is no reason to stop.
    if (issued) await revoke.mutateAsync(issued.id).catch(() => undefined);
    create.mutate({ uses: count, ttl_hours: kubernetesTokenTTLHours(count) });
  };
  const downloadManifest = async () => {
    setDownloading(true);
    setDownloadError(null);
    try {
      await download(`/devices/edge/daemonset.yaml${socket.trim() ? `?container_socket=${encodeURIComponent(socket.trim())}` : ''}`, 'picus-edge.yaml');
    } catch (error) {
      setDownloadError(error instanceof Error ? error.message : String(error));
    } finally {
      setDownloading(false);
    }
  };
  const busy = create.isPending || revoke.isPending;

  return (
    <div className="flex flex-col gap-3 px-4 py-3.5">
      <WarningBanner title={t('privilegeTitle')}>{t('privilegeBody')}</WarningBanner>
      {insecure && <WarningBanner title={edge('insecureTitle')}>{edge('insecureBody')}</WarningBanner>}
      <div className="grid grid-cols-[repeat(auto-fit,minmax(200px,1fr))] gap-3">
        <label className="flex flex-col gap-1 text-[13px]">
          <span className="font-medium">{t('nodes')}</span>
          <Input type="number" min={1} max={1000} disabled={!isAdmin} value={nodes} onChange={event => onNodesChange(event.target.value)} placeholder={t('nodesPlaceholder')} aria-invalid={nodes !== '' && !countOk} className="tabular-nums" />
        </label>
        <label className="flex flex-col gap-1 text-[13px]">
          <span className="inline-flex items-center gap-1 font-medium">{t('socket')}<InfoTip>{t('socketHint')}</InfoTip></span>
          <Input disabled={!isAdmin} value={socket} onChange={event => onSocketChange(event.target.value)} placeholder="/run/containerd/containerd.sock" spellCheck={false} className="font-mono" />
        </label>
      </div>
      {socket.trim() && <Consequence>{t('socketConsequence')}</Consequence>}
      <pre tabIndex={0} aria-label={t('commandLabel')} className="whitespace-pre-wrap break-words rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{command}</pre>
      {issued && (
        <div className="ui-reveal flex flex-col gap-1.5">
          <p className="inline-flex items-center gap-1 text-[13px] font-medium">{t('token')}<InfoTip>{t('tokenHint')}</InfoTip></p>
          <pre tabIndex={0} className="whitespace-pre-wrap break-all rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{issued.token}</pre>
          <p role="status" className="text-[13px] leading-5">{t(issued.uses === 1 ? 'tokenNoteSingle' : 'tokenNote', { count: issued.uses, time: formatAt(issued.expires_at, info.data?.site.timezone) })}</p>
        </div>
      )}
      {issued && copyFailed && <p role="alert" className="text-[13px] text-warn">{t('copyTokenFailed')}</p>}
      {create.isError && <p role="alert" className="text-[13px] text-bad">{create.error.message}</p>}
      {downloadError && <p role="alert" className="text-[13px] text-bad">{downloadError}</p>}
      {me.data && !isAdmin && <p className="text-[13px] text-muted">{edge('adminOnly')}</p>}
      {isAdmin && (
        <div className="flex flex-wrap gap-2">
          <Button variant="primary" disabled={busy || !countOk} onClick={() => void generate()}>{busy ? edge('generating') : issued ? edge('regenerate') : t('generate')}</Button>
          {issued && <Button onClick={() => void copy(issued.token, t('tokenCopied'))}>{t('copyToken')}</Button>}
          <Button disabled={downloading} onClick={() => void downloadManifest()}>
            {downloading && <Spinner />}
            {downloading ? t('downloading') : t('download')}
          </Button>
        </div>
      )}
    </div>
  );
}
