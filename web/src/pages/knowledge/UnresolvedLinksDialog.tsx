import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Button, Dialog, DialogContent, EmptyState, Pagination, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { listPageSize, useUnresolvedLinks } from './api';
import { RowsSkeleton } from './common';

/** The links inside the knowledge base that point to no document, a page at a time. */
export function UnresolvedLinksDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation('knowledge');
  const [page, setPage] = useState(1);
  const list = useUnresolvedLinks(page);
  const items = list.data?.items ?? [];
  const total = list.data?.total ?? 0;
  // Links fixed meanwhile can leave this page empty: go back to the last page that has rows.
  const lastPage = Math.max(1, Math.ceil(total / listPageSize));
  useEffect(() => {
    if (list.data && !list.isPlaceholderData && page > lastPage) setPage(lastPage);
  }, [list.data, list.isPlaceholderData, page, lastPage]);

  return (
    <Dialog open onOpenChange={open => !open && onClose()}>
      <DialogContent size="lg" title={t('links.unresolved')}>
        <div className={`motion-base min-h-0 overflow-auto overscroll-contain rounded-[10px] border border-line transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
          {list.isError ? (
            <EmptyState tone="bad" title={list.error.message} action={<Button onClick={() => list.refetch()}>{t('retry')}</Button>} />
          ) : list.isPending ? (
            <RowsSkeleton rows={3} />
          ) : items.length === 0 ? (
            <EmptyState title={t('links.noneUnresolved')} />
          ) : (
            <>
              <Table className="min-w-[520px]">
                <THead>
                  <Tr>
                    <Th>{t('links.columns.source')}</Th>
                    <Th>{t('links.columns.label')}</Th>
                    <Th>{t('links.columns.target')}</Th>
                  </Tr>
                </THead>
                <TBody>
                  {items.map((item, index) => (
                    // The same link text and target can repeat in one document, so the row's place is its key.
                    <Tr key={index}>
                      <Td className="py-2">
                        <Link to={`/knowledge/documents/${item.document.id}`} className="motion-fast font-medium text-fg no-underline transition-colors hover:text-accent-fg">{item.document.title}</Link>
                      </Td>
                      <Td className="break-words py-2 text-muted">{item.label || '—'}</Td>
                      <Td className="break-all py-2 font-mono text-xs text-dim">{item.target_path}</Td>
                    </Tr>
                  ))}
                </TBody>
              </Table>
              {total > 0 &&<Pagination page={page} pageSize={listPageSize} total={total} onPage={setPage} />}
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
