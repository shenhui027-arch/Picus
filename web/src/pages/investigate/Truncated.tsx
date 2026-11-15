import { useTranslation } from 'react-i18next';
import { Tooltip } from '../../ui';
import type { Report } from './api';

/** Whether the platform cut this field of the report short when it stored it ("root_cause", "evidence[2].finding", "gaps"). */
export function wasCut(report: Report, field: string): boolean {
  return report.truncated_fields?.includes(field) ?? false;
}

/** A quiet mark beside a field the platform cut short, so nothing reads as whole when it is not. */
export function Truncated({ report, field }: { report: Report; field: string }) {
  const { t } = useTranslation('investigate');
  if (!wasCut(report, field)) return null;
  return (
    <Tooltip content={t('fieldTruncatedHint')}>
      <span tabIndex={0} className="ml-1.5 inline-block whitespace-nowrap rounded border border-line px-1 align-middle text-[10px] font-normal leading-[14px] text-dim">
        {t('fieldTruncated')}
      </span>
    </Tooltip>
  );
}
