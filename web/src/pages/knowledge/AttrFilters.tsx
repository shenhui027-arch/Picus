import { useTranslation } from 'react-i18next';
import { FilterBox, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import { useDocumentFacets, type AttrFilter } from './api';

/** Radix Select cannot hold an empty value, so "all" is this stand-in; values are trimmed, so none is a lone space. */
const allValues = ' ';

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
          <FilterBox key={key} label={label}>
            <Select value={current === '' ? allValues : current} onValueChange={next => onChange({ [key]: next === allValues ? '' : next })}>
              <SelectTrigger aria-label={label} className="h-6 w-auto min-w-24 border-0 bg-transparent px-1"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value={allValues}>{t('list.filter.all')}</SelectItem>
                {options.map(option => <SelectItem key={option} value={option}>{option}</SelectItem>)}
              </SelectContent>
            </Select>
          </FilterBox>
        );
      })}
    </>
  );
}
