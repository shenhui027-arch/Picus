import { useTranslation } from 'react-i18next';
import { Button, CopyButton, Dialog, DialogContent, InfoTip } from '../../ui';
import { useRbacManifest } from './api';

const tokenCommand = "kubectl -n picus get secret picus-reader-token -o jsonpath='{.data.token}' | base64 -d";

/** The least a cluster has to grant Picus, ready to apply, and the command that reads the token back. */
export function RbacDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const { t } = useTranslation('kube');
  const manifest = useRbacManifest(open);
  const text = manifest.data?.manifest ?? '';
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent title={t('rbac.title')} size="lg" align="top">
        <div className="flex flex-col gap-1.5">
          <div className="flex items-center gap-2">
            <span className="text-[13px] font-medium">{t('rbac.manifest')}</span>
            <InfoTip>{t('rbac.manifestTip')}</InfoTip>
            <span className="ml-auto">{text && <CopyButton text={text} label={t('rbac.copyManifest')} actionText={t('rbac.copyManifest')} />}</span>
          </div>
          <div className="relative max-h-[46vh] min-h-[160px] overflow-auto rounded-lg border border-line bg-code-bg">
            {manifest.isPending && (
              <div role="status" aria-label={t('loading')} className="flex flex-col gap-2 p-4">
                {[0, 1, 2, 3, 4, 5].map(row => <span key={row} className="ui-skeleton h-3 rounded opacity-50" style={{ width: `${25 + ((row * 23) % 50)}%` }} />)}
              </div>
            )}
            {manifest.isError && (
              <div role="alert" className="flex flex-col items-start gap-2 p-4">
                <p className="text-[13px] text-bad">{manifest.error.message}</p>
                <Button size="sm" onClick={() => void manifest.refetch()}>{t('retry')}</Button>
              </div>
            )}
            {text && <pre className="page-enter min-w-max px-4 py-3 font-mono text-xs leading-5 text-code-fg">{text}</pre>}
          </div>
        </div>
        <div className="flex flex-col gap-1.5">
          <div className="flex items-center gap-1">
            <span className="text-[13px] font-medium">{t('rbac.token')}</span>
            <InfoTip>{t('rbac.tokenTip')}</InfoTip>
          </div>
          <div className="flex items-center gap-1 rounded-lg border border-line bg-code-bg py-1 pl-3 pr-1">
            <code className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap font-mono text-xs leading-7 text-code-fg">{tokenCommand}</code>
            <CopyButton text={tokenCommand} label={t('rbac.copyCommand')} showText={false} />
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
