import { useTranslation } from 'react-i18next';
import type { MapView } from './api';

export function HostLegend({ hosts }: { hosts: MapView['hosts'] }) {
  const { t } = useTranslation('topology');
  const coded = hosts.filter(host => host.code).sort((a, b) => (a.code ?? '').localeCompare(b.code ?? '', 'en', { numeric: true }));
  if (!coded.length) return null;
  return (
    <div className="min-w-0 border-t border-line pt-2">
      <div className="mb-1 font-medium text-muted">{t('kind.host')}</div>
      <dl className="grid max-h-36 grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 overflow-y-auto overscroll-contain font-mono text-xs">
        {coded.map(host => (
          <div className="contents" key={host.id}>
            <dt className="text-accent-fg">{host.code} <span aria-hidden className="text-dim">→</span></dt>
            <dd className="text-fg [overflow-wrap:anywhere]">{host.name}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}
