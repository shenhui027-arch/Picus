import { useEffect, useState } from 'react';
import { loadDocumentI18n } from '../../i18n';

type DocumentI18n = Awaited<ReturnType<typeof loadDocumentI18n>>;

/** Every namespace a report document reads, so it renders in one pass without suspending. */
export const REPORT_DOCUMENT_NAMESPACES = [
  'common', 'errors', 'reports', 'investigate', 'incidents', 'toolsets', 'topology', 'assistant', 'llm', 'evidence',
] as const;

export function loadReportI18n(language: string): Promise<DocumentI18n> {
  return loadDocumentI18n(language, REPORT_DOCUMENT_NAMESPACES);
}

/** The report's own translator once its locale files are in; null while they load. */
export function useReportI18n(language: string | undefined): DocumentI18n | null {
  const [loaded, setLoaded] = useState<{ language: string; i18n: DocumentI18n } | null>(null);
  useEffect(() => {
    if (!language) return;
    let cancelled = false;
    void loadReportI18n(language).then(instance => {
      if (!cancelled) setLoaded({ language, i18n: instance });
    });
    return () => {
      cancelled = true;
    };
  }, [language]);
  return loaded && loaded.language === language ? loaded.i18n : null;
}
