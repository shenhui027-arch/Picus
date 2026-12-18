import type { Tone } from '../../ui';
import type { ReportStatus } from './api';

// A candidate needs a human decision. Reserve amber for a gap in the evidence.
export const reportTone: Record<ReportStatus, Tone> = {
  queued: 'info',
  investigating: 'info',
  awaiting_review: 'accent',
  confirmed: 'ok',
  rejected: 'neutral',
  inconclusive: 'warn',
  failed: 'bad',
  skipped: 'neutral',
};

// The same terminal state can mean a missing model, exhausted retries or a model
// that explicitly reported insufficient evidence. Keep the original status for actions.
export function investigationLabel(status: ReportStatus, reason?: string) {
  if (status === 'confirmed') return 'panel.humanConfirmed';
  if (status === 'inconclusive') {
    if (reason === 'no_model') return 'outcome.algorithm';
    if (reason === 'model_unavailable') return 'outcome.unavailable';
    if (reason === 'model_inconclusive') return 'outcome.insufficient';
  }
  return `status.${status}`;
}
