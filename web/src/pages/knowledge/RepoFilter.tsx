import { useTranslation } from 'react-i18next';
import { FilterBox, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import type { RepoSummary } from './api';

/** Radix Select cannot hold an empty value, so "all sources" is this stand-in. */
const allSources = 'all';

/** Narrows documents to one repository source; shown only when there is at least one. */
export function RepoFilter({ repos, value, onChange }: { repos: RepoSummary[]; value: number | ''; onChange: (repo: number | '') => void }) {
  const { t } = useTranslation('knowledge');
  return (
    <FilterBox label={t('list.filter.source')}>
      <Select value={value === '' ? allSources : String(value)} onValueChange={next => onChange(next === allSources ? '' : Number(next))}>
        <SelectTrigger aria-label={t('list.filter.source')} className="h-6 w-auto min-w-24 border-0 bg-transparent px-1"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value={allSources}>{t('list.filter.allSources')}</SelectItem>
          {repos.map(repo => <SelectItem key={repo.id} value={String(repo.id)}>{repo.name}</SelectItem>)}
        </SelectContent>
      </Select>
    </FilterBox>
  );
}
