import { Check, ChevronDown } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Popover, PopoverContent, PopoverTrigger } from '../../ui';
import { cx } from '../../ui/cx';
import { masterDesign, vectorData } from './deckArtwork';
import { deckStyles, selectTemplate, type Template, type TemplateChoice } from './deckTemplates';
import type { ReportMeta } from './reportDoc';

// Thumbnails are a projection of the selected master. A new registered
// template cannot ship with an obsolete screenshot or a mismatched swatch.
function CoverSample({ template }: { template: Template }) {
  const { artwork, stock, bars } = masterDesign(template, 'Cover');
  const { label, headline, detail } = template.cover;
  return <svg aria-hidden="true" className="block w-full rounded-sm border border-line" viewBox="0 0 1280 720">
    <rect width="1280" height="720" fill={'#' + stock.background} />
    {bars.map(({ area, color }, i) =>
      <rect key={i} x={area.x} y={area.y} width={area.w} height={Math.max(4, area.h)} fill={'#' + color} />)}
    {artwork.map(({ area, svg }, i) =>
      <image key={i} x={area.x} y={area.y} width={area.w} height={area.h} href={vectorData(svg)} />)}
    <rect x={label.x} y={label.y} width={175} height={18} fill={'#' + stock.accent} />
    <path fill={'#' + stock.ink} d={'M' + headline.x + ' ' + (headline.y + 8) + 'h' + headline.w * .89 + 'v46h-' +
      headline.w * .89 + 'z m0 71h' + headline.w * .57 + 'v46h-' + headline.w * .57 + 'z'} />
    <rect x={detail.x} y={detail.y} width={330} height={14} fill={'#' + stock.secondary} />
  </svg>;
}

export function DeckTemplatePicker({ choice, purpose, disabled, onChange }: {
  choice: TemplateChoice;
  purpose?: ReportMeta['purpose'];
  disabled: boolean;
  onChange: (next: TemplateChoice) => void;
}) {
  const { t } = useTranslation('reports');
  const [open, setOpen] = useState(false);
  const active = selectTemplate(purpose, choice);
  const name = (id: TemplateChoice) => t('deck.' + id);
  const current = choice === 'auto' ? name('auto') + ' · ' + name(active.id) : name(choice);
  const choices: TemplateChoice[] = ['auto', ...deckStyles];
  return <Popover open={open} onOpenChange={setOpen}>
    <PopoverTrigger asChild>
      <Button disabled={disabled} variant="secondary" aria-label={t('deck.choose') + ' · ' + current} data-deck-picker="">
        <span className="w-7"><CoverSample template={active} /></span>
        {current}
        <ChevronDown size={13} aria-hidden />
      </Button>
    </PopoverTrigger>
    <PopoverContent align="end" aria-label={t('deck.choose')} className="w-[min(550px,calc(100vw-24px))] p-3">
      <div className="mb-2 px-1 text-xs font-semibold text-muted">{t('deck.choose')}</div>
      <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
        {choices.map(id => <button type="button" key={id} data-deck-choice={id}
          aria-pressed={id === choice} disabled={disabled}
          className={cx('min-w-0 rounded-md border p-1.5 text-left text-xs font-medium transition-colors',
            id === choice ? 'border-brand bg-accent-soft text-accent-text' : 'border-transparent text-muted hover:bg-panel-2 hover:text-fg')}
          onClick={() => { onChange(id); setOpen(false); }}>
          <CoverSample template={selectTemplate(purpose, id)} />
          <span className="mt-1.5 flex items-center justify-between gap-1">
            <span>{name(id)}</span>
            {id === choice && <Check className="shrink-0 text-brand" size={14} aria-hidden />}
          </span>
        </button>)}
      </div>
    </PopoverContent>
  </Popover>;
}
