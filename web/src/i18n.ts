import i18n, { type BackendModule } from 'i18next';
import LanguageDetector from 'i18next-browser-languagedetector';
import { initReactI18next } from 'react-i18next';

/** Each language is named in itself, so it stays readable to someone who cannot read the current one. */
export const languages = [
  { code: 'zh-CN', name: '简体中文' },
  { code: 'zh-TW', name: '繁體中文' },
  { code: 'en', name: 'English' },
] as const;

export type Language = (typeof languages)[number]['code'];

const siteLanguage = typeof document === 'undefined' ? undefined : document.documentElement.lang;
const fallback: Language = languages.find(language => language.code === siteLanguage)?.code ?? 'zh-CN';

/** Loads one namespace of one language on demand; Vite splits every locale file into its own chunk. */
const backend: BackendModule = {
  type: 'backend',
  init() {},
  read(language, namespace, callback) {
    const load = (name: string) => import(`./locales/${language}/${name}.json`).then(module => module.default);
    const resource = namespace === 'incidents'
      ? Promise.all([load(namespace), ...['Security', 'Fault', 'Anomaly', 'Malware'].map(category => load(`hostRules${category}`))])
        .then(([incidents, ...checks]) => ({
          ...incidents,
          hostCheckTitles: Object.fromEntries((checks as Record<string, { title: string }>[])
            .flatMap(category => Object.entries(category).map(([id, text]) => [id, text.title]))),
        }))
      : load(namespace);
    resource.then(
      messages => callback(null, messages),
      error => callback(error, null),
    );
  },
};

/** Folds whatever the browser reports ("zh-HK", "zh-Hant-TW", "en-GB", ...) into a supported language. */
function toSupported(detected: string): Language {
  const code = detected.toLowerCase();
  if (/^zh-(tw|hk|mo)\b/.test(code) || code.includes('hant')) return 'zh-TW';
  if (code.startsWith('zh')) return 'zh-CN';
  if (code.startsWith('en')) return 'en';
  return fallback;
}

function syncDocumentLang(language: string | undefined) {
  if (typeof document !== 'undefined' && language) {
    document.documentElement.lang = language;
  }
}

i18n.on('languageChanged', syncDocumentLang);

i18n
  .use(backend)
  .use(LanguageDetector)
  .use(initReactI18next)
  .init({
    supportedLngs: languages.map(language => language.code),
    fallbackLng: fallback,
    // "zh-CN" must not also pull in a bare "zh".
    load: 'currentOnly',
    ns: ['common', 'errors'],
    defaultNS: 'common',
    detection: {
      order: ['localStorage', 'navigator'],
      lookupLocalStorage: 'picus.lang',
      caches: ['localStorage'],
      convertDetectedLanguage: toSupported,
    },
    // React already escapes what it renders.
    interpolation: { escapeValue: false },
  })
  .then(() => {
    syncDocumentLang(i18n.language);
  });

export { i18n };
export default i18n;
