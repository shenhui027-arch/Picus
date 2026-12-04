import { useTranslation } from 'react-i18next';
import { FilterSelect } from '../../ui';
import { useDocumentFacets, type AttrFilter } from './api';

const attrKeys = ['service', 'environment'] as const;

/** The URL parameters of the attribute filters, as the list and the search page keep them. */
export function readAttrFilter(params: URLSearchParams): AttrFilter {
  return { service: params.get('service') ?? '', environment: params.get('environment') ?? '' };
}

/** One select per attribute that any document has a value for; the values come from the facets. */
export function AttrFilters({ value, onChange }: { value: AttrFilter; onChange: (change: Partial<AttrFilter>) => void }) {
  const { t } = useTranslation('knowledge');
  const facets = useDocumentFacets().data;
  return (
    <>
      {attrKeys.map(key => {
        const values = facets?.[key].map(item => item.value) ?? [];
        const current = value[key];
        // A value from a shared link that no document holds any more still shows as chosen.
        const options = current && !values.includes(current) ? [current, ...values] : values;
        if (options.length === 0) return null;
        const label = t(`attrs.${key}`);
        return (
          <FilterSelect
            key={key}
            label={label}
            value={current}
            onChange={next => onChange({ [key]: next })}
            options={[{ value: '', label: t('list.filter.all') }, ...options.map(option => ({ value: option, label: option }))]}
          />
        );
      })}
    </>
  );
}
