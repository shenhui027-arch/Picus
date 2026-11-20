import { BellOff } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useMe } from '../../lib/session';
import { Button, Tooltip } from '../../ui';
import { useSilences } from './api';
import { SilenceDialog, type SilenceSeed } from './SilenceDialog';

/**
 * "Silence" on an object's page (an incident, a host, a service): opens the silence dialog with the
 * object's labels ticked. Unusable, with the reason on hover, without an Alertmanager or the role.
 */
export function SilenceButton({ seed, subject }: { seed: SilenceSeed; subject?: string }) {
  const { t } = useTranslation('silences');
  const me = useMe();
  const list = useSilences();
  const [open, setOpen] = useState(false);
  const canOperate = me.data?.role === 'admin' || me.data?.role === 'operator';
  const reason = list.data?.configured === false ? t('button.notConfigured') : !canOperate ? t('forbidden') : null;
  const button = <Button size="sm" disabled={!!reason || list.isPending} onClick={() => setOpen(true)}><BellOff size={14} aria-hidden />{t('button.label')}</Button>;
  return (
    <>
      {reason ? <Tooltip content={reason}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{button}</span></Tooltip> : button}
      {!reason && <SilenceDialog open={open} onOpenChange={setOpen} seed={seed} subject={subject} />}
    </>
  );
}
