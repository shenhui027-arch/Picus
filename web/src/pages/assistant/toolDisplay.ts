import { useTranslation } from 'react-i18next';

export function useToolDisplayName() {
  const { t: tToolsets } = useTranslation('toolsets', { useSuspense: false });
  const { t: tReports } = useTranslation('reports', { useSuspense: false });
  return (name: string, delegate = false): string => {
    if (delegate) return name;
    const fromToolsets = tToolsets(`tools.${name}.name`, { defaultValue: '' });
    if (fromToolsets) return fromToolsets;
    const fromReports = tReports(`evidence.tools.${name}`, { defaultValue: '' });
    return fromReports || name;
  };
}
