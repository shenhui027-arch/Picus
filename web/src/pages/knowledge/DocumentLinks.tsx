import { ExternalLink } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { StatusPill } from '../../ui';
import type { Backlink, DocumentDetail, OutgoingLink } from './api';

/** Longer lists start folded to this many entries. */
const folded = 8;

const titleLink = 'motion-fast font-medium text-fg no-underline transition-colors hover:text-accent-fg';

/** Only these schemes are opened; anything else (javascript:, data:, a custom one) stays text. */
const openable = new Set(['http:', 'https:', 'mailto:']);

/** The address of an external link, or null when it is not safe to open. */
function externalUrl(target: string): URL | null {
  try {
    // `//host/path` takes the page's own scheme.
    const url = new URL(target, window.location.href);
    return openable.has(url.protocol) ? url : null;
  } catch {
    return null;
  }
}

/** The document's outgoing links and the documents that link to it; nothing when there are neither. */
export function DocumentLinks({ doc }: { doc: DocumentDetail }) {
  const { t } = useTranslation('knowledge');
  const { links, backlinks } = doc;
  if (links.length === 0 && backlinks.length === 0) return null;
  return (
    <section aria-label={t('links.title')} className="mt-6 border-t border-line pt-4">
      <h2 className="mb-2.5 text-xs font-semibold text-muted">{t('links.title')}</h2>
      <div className={`grid gap-x-8 gap-y-4 ${links.length > 0 && backlinks.length > 0 ? 'md:grid-cols-2' : ''}`}>
        {links.length > 0 && (
          <LinkList title={t('links.outgoing')} items={links.map((link, index) => <OutgoingItem key={index} link={link} />)} />
        )}
        {backlinks.length > 0 && (
          <LinkList title={t('links.incoming')} items={backlinks.map(link => <BacklinkItem key={link.document.id} link={link} />)} />
        )}
      </div>
    </section>
  );
}

function LinkList({ title, items }: { title: string; items: ReactNode[] }) {
  const { t } = useTranslation('knowledge');
  const [all, setAll] = useState(false);
  const shown = all ? items : items.slice(0, folded);
  return (
    <section className="min-w-0">
      <h3 className="mb-1.5 text-xs text-muted">
        {title} <span className="tabular-nums text-dim">{items.length}</span>
      </h3>
      <ul className="m-0 flex list-none flex-col gap-1 p-0 text-[13px] leading-5">{shown}</ul>
      {items.length > shown.length && (
        <button type="button" onClick={() => setAll(true)} className="motion-fast mt-1.5 text-[13px] font-medium text-accent-fg transition-colors hover:brightness-110">
          {t('links.showAll', { count: items.length })}
        </button>
      )}
    </section>
  );
}

function OutgoingItem({ link }: { link: OutgoingLink }) {
  const { t } = useTranslation('knowledge');
  const label = link.label || link.target;
  if (link.document) {
    return (
      <li className="min-w-0 break-words">
        <Link to={`/knowledge/documents/${link.document.id}`} className={titleLink}>{link.document.title}</Link>
      </li>
    );
  }
  if (link.external) {
    const url = externalUrl(link.target);
    const host = url ? (url.protocol === 'mailto:' ? url.pathname : url.host) : link.target;
    return (
      <li className="flex min-w-0 items-baseline gap-1.5">
        {url ? (
          <a href={url.href} target="_blank" rel="noreferrer noopener" className={`${titleLink} inline-flex min-w-0 items-baseline gap-1 break-words`}>
            {label}
            <ExternalLink size={12} aria-hidden className="shrink-0 self-center text-dim" />
            <span className="sr-only">{t('links.newWindow')}</span>
          </a>
        ) : (
          <span className="min-w-0 break-words text-muted">{label}</span>
        )}
        <span className="min-w-0 truncate font-mono text-xs text-dim">{host}</span>
      </li>
    );
  }
  return (
    <li className="flex min-w-0 flex-wrap items-baseline gap-x-1.5 text-dim">
      <span className="break-words">{label}</span>
      <span className="break-all font-mono text-xs">{link.target}</span>
      <StatusPill tone="neutral">{t('links.notFound')}</StatusPill>
    </li>
  );
}

function BacklinkItem({ link }: { link: Backlink }) {
  const to = link.section >= 0 ? `/knowledge/documents/${link.document.id}?section=${link.section}` : `/knowledge/documents/${link.document.id}`;
  return (
    <li className="min-w-0 break-words">
      <Link to={to} className={titleLink}>{link.document.title}</Link>
      {link.heading && link.heading !== link.document.title && <span className="ml-1.5 text-xs text-dim">{link.heading}</span>}
    </li>
  );
}
