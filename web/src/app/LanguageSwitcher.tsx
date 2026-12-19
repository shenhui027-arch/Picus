import { Languages } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { languages, type Language } from '../i18n';
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from '../ui/DropdownMenu';

/** The current language's name (in itself) with a menu of all languages; for pages that have no user menu. */
export function LanguageSwitcher() {
  const { t, i18n } = useTranslation();
  const current = languages.find(language => language.code === i18n.resolvedLanguage) ?? languages[0];
  return (
    <DropdownMenu>
      <DropdownMenuTrigger aria-label={t('userMenu.language')} className="motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg px-2.5 text-[13px] text-muted transition-colors hover:bg-panel hover:text-fg">
        <Languages size={15} aria-hidden />
        {current.name}
      </DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuRadioGroup value={current.code} onValueChange={code => void i18n.changeLanguage(code as Language)}>
          {languages.map(language => <DropdownMenuRadioItem key={language.code} value={language.code}>{language.name}</DropdownMenuRadioItem>)}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
