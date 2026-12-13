import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { ResolvedBlock } from '../types';

export function ReportOutline({ blocks, focusBlock }: {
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
  const firstChart = sections.find(({ block }) => block.type === 'chart')?.block;

  useEffect(() => {
    const bar = nav.current;
    const sheet = bar?.parentElement;
    if (!bar || !sheet) return;
    const targets = Array.from(sheet.querySelectorAll<HTMLElement>('.report-dash-grid > [data-block-key]'));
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
      setCurrent(active?.dataset.blockType === 'chart' ? firstChart?.key ?? '' : active?.dataset.blockKey ?? '');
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
    const bar = nav.current;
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
    sheet.querySelector('header')?.focus({ preventScroll: true });
    sheet.scrollIntoView({ block: 'start' });
  };

  return (
    <nav ref={nav} aria-label={t('detail.outline')} className="report-outline print:hidden" data-export-hide="">
      <button type="button" data-section-target="" aria-current={!current ? 'location' : undefined} onClick={overview}>
        {t('detail.overview')}
      </button>
      {sections.map(({ block }) => {
        if (block.type === 'chart' && block !== firstChart) return null;
        const label = block.type === 'chart' ? t('blocks.defaultTitle.chart')
          : labels[block.key] || block.title || t(`blocks.defaultTitle.${block.type}`, { defaultValue: block.type });
        return (
          <button key={block.key} type="button" data-section-target={block.key} title={label}
            aria-current={block.key === current ? 'location' : undefined} onClick={() => focusBlock(block.key)}>
            {label}
          </button>
        );
      })}
    </nav>
  );
}
