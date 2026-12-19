import { List } from 'lucide-react';
import { useEffect, useRef, useState, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from '../../../ui';
import type { ResolvedBlock } from '../types';

export function ReportOutline({ blocks, investigation, focusBlock, reviewOrigin }: {
  reviewOrigin: RefObject<HTMLElement | null>;
  investigation: boolean;
  blocks: { block: ResolvedBlock }[];
  focusBlock: (key: string) => void;
}) {
  const { t } = useTranslation('reports');
  const nav = useRef<HTMLElement>(null);
  const [current, setCurrent] = useState('');
  const labels: Record<string, string> = {
    candidates: t('detail.crossCheck'),
    verification: t('detail.keyChecks'),
    gaps: t('detail.evidenceGaps'),
    evidence: t('blocks.defaultTitle.evidence'),
    actions: t('blocks.defaultTitle.action_list'),
    timeline: t('blocks.defaultTitle.timeline'),
  };
  const sections = blocks.filter(({ block }) => block.type !== 'callout' || block.fold);
  const firstChart = investigation ? sections.find(({ block }) => block.type === 'chart')?.block : undefined;
  const entries = sections.flatMap(({ block }) => {
    if (firstChart && block.type === 'chart' && block !== firstChart) return [];
    const label = block === firstChart ? t('blocks.defaultTitle.chart')
      : (investigation && labels[block.key]) || block.title || t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type });
    return [{ key: block.key, label }];
  });

  useEffect(() => {
    const bar = nav.current;
    const sheet = bar?.parentElement;
    if (!bar || !sheet) return;
    const targets = Array.from(sheet.querySelectorAll<HTMLElement>('.report-dash-grid > section[data-block-key]'));
    let frame = 0;
    const update = () => {
      frame = 0;
      const top = bar.getBoundingClientRect().bottom;
      const edge = top + 24;
      // At the end of the report a short section cannot scroll all the way to the top.
      const focused = document.activeElement?.closest<HTMLElement>('[data-block-key]');
      const rect = focused?.getBoundingClientRect();
      const active = focused && rect && sheet.contains(focused) && rect.top >= top && rect.top < window.innerHeight
        ? focused : targets.find(el => {
          const bounds = el.getBoundingClientRect();
          return bounds.top <= edge && bounds.bottom > edge;
        });
      const key = firstChart && active?.dataset.blockType === 'chart' ? firstChart.key : active?.dataset.blockKey;
      // Keep the preceding section active in the gutter between cards.
      if (key || !targets.length || targets[0].getBoundingClientRect().top > edge) setCurrent(key ?? '');
    };
    const schedule = () => { if (!frame) frame = requestAnimationFrame(update); };
    const observer = new ResizeObserver(schedule);
    observer.observe(sheet);
    sheet.addEventListener('focusin', schedule);
    document.addEventListener('scroll', schedule, true);
    return () => {
      sheet.removeEventListener('focusin', schedule);
      document.removeEventListener('scroll', schedule, true);
      observer.disconnect();
      cancelAnimationFrame(frame);
    };
  }, [blocks, firstChart]);

  useEffect(() => {
    const bar = nav.current?.querySelector<HTMLElement>('.report-outline-tabs');
    const button = bar?.querySelector<HTMLElement>('[aria-current]');
    if (!bar || !button) return;
    const left = button.offsetLeft;
    if (left < bar.scrollLeft || left + button.offsetWidth > bar.scrollLeft + bar.clientWidth) {
      bar.scrollLeft = left - (bar.clientWidth - button.offsetWidth) / 2;
    }
  }, [current]);

  const overview = () => {
    const sheet = nav.current?.parentElement;
    if (!sheet) return;
    const origin = reviewOrigin.current;
    if (origin && sheet.contains(origin) && origin.getClientRects().length) {
      origin.focus({ preventScroll: true });
      origin.scrollIntoView({ block: 'center' });
      return;
    }
    (sheet.querySelector<HTMLElement>(':scope > header') ?? sheet).focus({ preventScroll: true });
    sheet.scrollIntoView({ block: 'start' });
  };

  return (
    <nav ref={nav} aria-label={t('detail.outline')} className="report-outline print:hidden" data-export-hide="">
      {entries.length > 4 && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              aria-label={t('detail.outline')}
              className="grid w-10 shrink-0 place-items-center text-muted hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent"
            >
              <List size={16} aria-hidden />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start">
            <DropdownMenuRadioGroup
              value={current}
              onValueChange={value => (value ? focusBlock(value) : overview())}
            >
              <DropdownMenuRadioItem value="">{t('detail.overview')}</DropdownMenuRadioItem>
              {entries.map(({ key, label }) => (
                <DropdownMenuRadioItem key={key} value={key}>{label}</DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      <div className="report-outline-tabs">
        <button type="button" data-section-target="" aria-current={!current ? 'location' : undefined} onClick={overview}>
          {t('detail.overview')}
        </button>
        {entries.map(({ key, label }) => (
          <button key={key} type="button" data-section-target={key} title={label}
            aria-current={key === current ? 'location' : undefined} onClick={() => focusBlock(key)}>
            {label}
          </button>
        ))}
      </div>
    </nav>
  );
}
