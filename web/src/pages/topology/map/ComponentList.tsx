import { useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Pagination } from '../../../../packages/ui/src/data.js';
import { NodeRestartMark } from '../../restarts/RestartMark';
import type { MapComponent } from './api';

const COMPONENT_PAGE_SIZE = 20;

export function ComponentList({ items, label, detail, onSelect, scroll }: {
  items: MapComponent[];
  label: string;
  detail: (comp: MapComponent) => string | undefined;
  onSelect: (comp: MapComponent) => void;
  scroll?: boolean;
}) {
  const { t } = useTranslation('ui');
  const [requested, setRequested] = useState(1);
  const pages = Math.ceil(items.length / COMPONENT_PAGE_SIZE);
  const page = Math.min(requested, pages);
  const first = useRef<HTMLButtonElement>(null);
  const focusFirst = useRef(false);
  useLayoutEffect(() => {
    if (focusFirst.current) {
      focusFirst.current = false;
      first.current?.focus();
    }
  }, [page]);
  return (
    <>
      <ul className={scroll ? 'm-0 flex max-h-60 list-none flex-col gap-1 overflow-y-auto p-0' : 'm-0 flex list-none flex-col gap-0.5 p-0'}>
        {items.slice((page - 1) * COMPONENT_PAGE_SIZE, page * COMPONENT_PAGE_SIZE).map((comp, i) => (
          <li key={comp.key} className="flex items-center gap-1">
            <button
              ref={i === 0 ? first : undefined}
              type="button"
              title={comp.fullName ?? comp.name}
              onClick={() => onSelect(comp)}
              className="motion-fast flex min-w-0 flex-1 items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs transition-colors hover:bg-panel-2"
            >
              <span className="min-w-0 flex-1 truncate text-fg">{comp.name}</span>
              <span className="max-w-1/2 truncate text-[11px] text-dim">{detail(comp)}</span>
            </button>
            <NodeRestartMark ids={comp.node_ids} />
          </li>
        ))}
      </ul>
      {pages > 1 && (
        <Pagination
          aria-label={label}
          page={page}
          pageCount={pages}
          previousLabel={t('pagination.previous')}
          nextLabel={t('pagination.next')}
          onPageChange={next => {
            focusFirst.current = true;
            setRequested(next);
          }}
        />
      )}
    </>
  );
}
