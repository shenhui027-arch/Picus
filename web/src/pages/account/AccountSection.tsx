import { useTranslation } from 'react-i18next';
import { languages, type Language } from '../../i18n';
import { useMe } from '../../lib/session';
import { InfoTip, Panel, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, SkeletonRows, toast } from '../../ui';
import { BindPanel } from '../imbot/BindPanel';
import { PasswordForm } from './PasswordForm';

/** The signed-in user's own settings: who they are, the interface language, and the password. */
export function AccountSection() {
  const { t } = useTranslation('auth', { keyPrefix: 'account' });
  const { t: tp } = useTranslation('auth', { keyPrefix: 'password' });
  const { t: tc, i18n } = useTranslation();
  const me = useMe();
  const user = me.data;
  if (me.isPending) {
    return (
      <div className="grid max-w-[1120px] grid-cols-1 items-start gap-4 lg:grid-cols-2">
        <div className="flex flex-col gap-4">
          <Panel><SkeletonRows rows={4} /></Panel>
          <Panel><SkeletonRows rows={2} /></Panel>
        </div>
        <Panel><SkeletonRows rows={3} /></Panel>
      </div>
    );
  }
  if (!user) return null;
  return (
    <div className="grid max-w-[1120px] grid-cols-1 items-start gap-4 lg:grid-cols-2">
      <div className="flex flex-col gap-4">
        <Panel title={t('info.title')}>
          <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-2 px-[var(--panel-gutter)] py-3.5 text-[13px]">
            <dt className="text-muted">{t('info.username')}</dt><dd className="break-all">{user.username}</dd>
            {user.display_name && <><dt className="text-muted">{t('info.displayName')}</dt><dd className="break-all">{user.display_name}</dd></>}
            <dt className="text-muted">{t('info.role')}</dt><dd>{tc(`roles.${user.role}`)}</dd>
          </dl>
        </Panel>
        <Panel title={t('language')}>
          <div className="px-[var(--panel-gutter)] py-3.5">
            <Select value={i18n.resolvedLanguage} onValueChange={code => void i18n.changeLanguage(code as Language)}>
              <SelectTrigger aria-label={t('language')} className="w-full max-w-xs"><SelectValue /></SelectTrigger>
              <SelectContent>
                {languages.map(language => <SelectItem key={language.code} value={language.code}>{language.name}</SelectItem>)}
              </SelectContent>
            </Select>
          </div>
        </Panel>
        <BindPanel />
      </div>
      {/* What else the change does is said on demand, not as a standing paragraph. */}
      <Panel title={t('password.title')} actions={<InfoTip side="left">{t('password.effect')}</InfoTip>}>
        <div className="px-[var(--panel-gutter)] py-3.5">
          <PasswordForm onDone={() => toast({ title: tp('updated'), tone: 'ok' })} />
        </div>
      </Panel>
    </div>
  );
}
