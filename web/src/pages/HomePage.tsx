import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { allNavItems } from '../app/nav';
import { isBuilt } from '../app/pages';
import { useComponents, useSystemInfo, type ComponentStatus } from '../lib/session';
import { StatusPill, type Tone } from '../ui';

const statusTone: Record<ComponentStatus['status'], Tone> = { ok: 'ok', down: 'bad', not_configured: 'neutral' };

/** The home page of the skeleton: what this installation is, and which parts are not built yet. */
export function HomePage() {
  const { t } = useTranslation('home');
  const { t: tc } = useTranslation();
  const info = useSystemInfo();
  const components = useComponents();
  const pending = allNavItems.filter(item => !isBuilt(item.path));
  return (
    <div className="flex flex-col gap-4 px-7 py-5">
      <header>
        <h1 className="text-xl font-semibold leading-7">{t('title')}</h1>
        <p className="mt-0.5 text-[13px] text-muted">
          {info.data ? t('subtitle', { site: info.data.site.name, timezone: info.data.site.timezone }) : info.isError ? t('infoFailed') : t('infoLoading')}
        </p>
      </header>
      <section className="rounded-[10px] border border-line bg-panel px-4 py-3.5">
        <h2 className="text-sm font-semibold">{t('overview.title')}</h2>
        <p className="mt-1 text-[13px] text-muted">{t('overview.body')}</p>
        <p className="mt-2 flex gap-4 text-[13px]">
          <Link to="/devices" className="text-accent-fg hover:underline">{tc('nav.items.devices.label')}</Link>
          <Link to="/incidents" className="text-accent-fg hover:underline">{tc('nav.items.incidents.label')}</Link>
        </p>
      </section>
      <section className="rounded-[10px] border border-line bg-panel">
        <h2 className="border-b border-panel-2 px-4 py-3 text-sm font-semibold">{t('components.title')}</h2>
        {components.isPending && <p role="status" className="px-4 py-3 text-[13px] text-muted">{t('components.checking')}</p>}
        {components.isError && <p role="alert" className="px-4 py-3 text-[13px] text-bad">{t('components.loadFailed', { message: components.error.message })}</p>}
        {components.data && (
          <ul className="text-[13px]">
            {components.data.map(component => (
              <li key={component.name} className="flex items-center gap-3 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
                <span className="w-28 shrink-0 font-medium">{component.name}</span>
                <span className="w-36 shrink-0 text-muted">{t(`components.role.${component.name}`, { defaultValue: component.role })}</span>
                <StatusPill tone={statusTone[component.status]}>{t(`components.status.${component.status}`)}</StatusPill>
                <span className="min-w-0 flex-1 text-muted">
                  {component.code ? t(`components.detail.${component.code}`, { value: component.value, defaultValue: component.detail }) : component.detail}
                </span>
              </li>
            ))}
          </ul>
        )}
      </section>
      <section className="rounded-[10px] border border-line bg-panel">
        <h2 className="border-b border-panel-2 px-4 py-3 text-sm font-semibold">{t('pending.title')}</h2>
        <ul className="text-[13px]">
          {pending.map(item => (
            <li key={item.path} className="flex items-center gap-3 border-t border-panel-2 px-4 py-2.5 first:border-t-0">
              <item.icon size={16} strokeWidth={1.8} aria-hidden className="shrink-0 text-dim" />
              <Link to={item.path} className="w-36 shrink-0 font-medium text-fg">{tc(`nav.items.${item.key}.label`)}</Link>
              <span className="min-w-0 flex-1 text-muted">{tc(`nav.items.${item.key}.summary`)}</span>
              <span className="shrink-0 rounded bg-panel-2 px-1.5 font-mono text-xs text-muted">{item.milestone}</span>
            </li>
          ))}
        </ul>
      </section>
    </div>
  );
}
