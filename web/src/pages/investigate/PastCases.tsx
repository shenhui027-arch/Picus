import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Disclosure } from '../../../packages/ui/src/detail';
import { postmortemPath } from '../postmortem/api';
import { Badge, type Tone } from '../../ui';
import type { PastCase } from './pastCaseData';

const tones: Record<PastCase['kind'], Tone> = { confirmed: 'ok', rejected: 'warn', postmortem: 'neutral' };

/** What history the investigation was shown: earlier confirmed conclusions, rejected ones and postmortems, each linked to its incident. */
export function PastCases({ cases }: { cases: PastCase[] }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'pastCases' });
  return (
    <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
      {cases.map((item, index) => (
        <li key={`${item.kind}-${item.incident_id}-${item.report_id ?? index}`} className="flex flex-col gap-0.5 text-[13px] leading-5 [overflow-wrap:anywhere]">
          <span className="flex flex-wrap items-center gap-2">
            <Badge tone={tones[item.kind] ?? 'neutral'}>{t(`kind.${item.kind}`)}</Badge>
            {item.kind === 'postmortem' ? (
              <>
                <span>{item.title}</span>
                <Link to={postmortemPath(item.incident_id)} className="text-accent-fg hover:underline">
                  {t('reviews', { id: item.incident_id })}
                </Link>
              </>
            ) : (
              <Link to={`/incidents/${item.incident_id}${item.report_id ? `?report=${item.report_id}#investigation` : ''}`}
                className="text-accent-fg hover:underline">
                {item.title}{item.report_id ? ` · #${item.report_id}` : ''}
              </Link>
            )}
            {item.matched.length > 0 && <span className="text-dim">{item.matched.join(' · ')}</span>}
          </span>
          {item.lesson && <span className="text-muted">{item.lesson}</span>}
          {item.content && (
            <Disclosure title={t('excerpt')} className="!border-0">
              <div className="whitespace-pre-wrap text-muted">{item.content}</div>
            </Disclosure>
          )}
        </li>
      ))}
    </ul>
  );
}
