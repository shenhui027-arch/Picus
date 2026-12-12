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
