import { Info } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { languages, type Language } from '../../i18n';
import { useMe } from '../../lib/session';
import { Panel, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, toast, Tooltip } from '../../ui';
import { PasswordForm } from './PasswordForm';

/** The signed-in user's own settings: who they are, the interface language, and the password. */
export function AccountSection() {
  const { t } = useTranslation('auth', { keyPrefix: 'account' });
  const { t: tp } = useTranslation('auth', { keyPrefix: 'password' });
  const { t: tc, i18n } = useTranslation();
  const me = useMe();
  const user = me.data;
  if (!user) return null;
  return (
    <div className="flex max-w-[560px] flex-col gap-4">
      <Panel title={t('info.title')}>
        <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-2 px-4 py-3.5 text-[13px]">
          <dt className="text-muted">{t('info.username')}</dt><dd className="break-all">{user.username}</dd>
          {user.display_name && <><dt className="text-muted">{t('info.displayName')}</dt><dd className="break-all">{user.display_name}</dd></>}
          <dt className="text-muted">{t('info.role')}</dt><dd>{tc(`roles.${user.role}`)}</dd>
        </dl>
      </Panel>
      <Panel title={t('language')}>
        <div className="px-4 py-3.5">
          <Select value={i18n.resolvedLanguage} onValueChange={code => void i18n.changeLanguage(code as Language)}>
            <SelectTrigger aria-label={t('language')}><SelectValue /></SelectTrigger>
            <SelectContent>
              {languages.map(language => <SelectItem key={language.code} value={language.code}>{language.name}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
      </Panel>
      <Panel
        title={t('password.title')}
        actions={(
          // What else the change does; said once, on demand, rather than as a standing paragraph.
          <Tooltip content={t('password.effect')} side="left">
            <button type="button" aria-label={t('password.effect')} className="grid size-6 place-items-center rounded-md text-dim transition-colors hover:text-fg"><Info size={15} aria-hidden /></button>
          </Tooltip>
        )}
      >
        <div className="px-4 py-3.5">
          <PasswordForm onDone={() => toast({ title: tp('updated'), tone: 'ok' })} />
        </div>
      </Panel>
    </div>
  );
}
