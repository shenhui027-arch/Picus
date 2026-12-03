import { useTranslation } from 'react-i18next';
import { useLeaveGuard } from '../../../lib/leave';
import { Button, Dialog, DialogContent, DialogFooter } from '../../../ui';

export function WorkspaceLeaveDialog({ activeSessions, onStay }: { activeSessions: number; onStay: () => void }) {
  const { t } = useTranslation('terminalWorkspace');
  const leave = useLeaveGuard(activeSessions > 0);
  const stay = () => { leave.stay(); onStay(); };

  return (
    <Dialog open={leave.held} onOpenChange={open => { if (!open) stay(); }}>
      <DialogContent size="sm" title={t('leave.title')} description={activeSessions > 0 ? t('leave.text', { count: activeSessions }) : undefined}>
        <DialogFooter>
          <Button data-autofocus onClick={stay}>{t('leave.stay')}</Button>
          <Button variant="danger" onClick={leave.leave}>{t('leave.confirm')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
