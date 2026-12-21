import { Link } from 'react-router';
import { useTranslation } from 'react-i18next';
import { sourceLinkFor } from '../../pages/evidence/sourceLink';

export default function TraceLink({ traceId, at }: { traceId: string; at: string }) {
  const { t } = useTranslation('evidence');
  if (!/^[a-f0-9]{16,32}$/i.test(traceId)) return null;
  const link = sourceLinkFor({ tool: 'get_trace', args: { trace_id: traceId }, at });
  return link && <Link to={link.href} target="_blank" rel="noreferrer" className="text-accent-text hover:underline">{t('source.traces')} ↗</Link>;
}
