import { useViewport, ViewportPortal } from '@xyflow/react';
import { GripHorizontal, Trash2 } from 'lucide-react';
import { useRef, type PointerEvent as ReactPointerEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { IconButton } from '../../ui';
import { cx } from '../../ui/cx';
import type { CanvasNote } from './api';
import { limits } from './model';

export const NOTE_COLORS = ['neutral', 'accent', 'ok', 'warn', 'bad'] as const;
export type NoteColor = (typeof NOTE_COLORS)[number];

const MIN_W = 180;
const MIN_H = 100;
const SNAP = 10;

const snap = (value: number) => Math.round(value / SNAP) * SNAP;

const colorSwatch: Record<NoteColor, string> = {
  neutral: 'bg-muted',
  accent: 'bg-accent-fg',
  ok: 'bg-ok',
  warn: 'bg-warn',
  bad: 'bg-bad',
};

interface NotesLayerProps {
  notes: CanvasNote[];
  readOnly: boolean;
  onChangeNote?: (id: string, patch: Partial<CanvasNote>, coalesceKey?: string) => void;
  onCommitNote?: () => void;
  onDeleteNote?: (id: string) => void;
}

function NoteBox({
  note,
  zoom,
  readOnly,
  onChange,
  onCommit,
  onDelete,
}: {
  note: CanvasNote;
  zoom: number;
  readOnly: boolean;
  onChange?: (patch: Partial<CanvasNote>, coalesceKey?: string) => void;
  onCommit?: () => void;
  onDelete?: () => void;
}) {
  const { t } = useTranslation('workflows');
  const gesture = useRef<{
    kind: 'move' | 'resize';
    startX: number;
    startY: number;
    origX: number;
    origY: number;
    origW: number;
    origH: number;
    token: string;
  } | null>(null);

  const color: NoteColor = NOTE_COLORS.includes(note.color as NoteColor) ? (note.color as NoteColor) : 'neutral';

  const startGesture = (kind: 'move' | 'resize', event: ReactPointerEvent<HTMLElement>) => {
    if (readOnly || event.button !== 0) return;
    event.stopPropagation();
    event.currentTarget.setPointerCapture(event.pointerId);
    gesture.current = {
      kind,
      startX: event.clientX,
      startY: event.clientY,
      origX: note.x,
      origY: note.y,
      origW: note.width,
      origH: note.height,
      token: `note-${kind}-${note.id}-${Date.now()}`,
    };
  };

  const moveGesture = (event: ReactPointerEvent<HTMLElement>) => {
    const active = gesture.current;
    if (!active) return;
    event.stopPropagation();
    const dx = (event.clientX - active.startX) / (zoom || 1);
    const dy = (event.clientY - active.startY) / (zoom || 1);
    if (active.kind === 'move') {
      onChange?.({ x: snap(active.origX + dx), y: snap(active.origY + dy) }, active.token);
    } else {
      onChange?.(
        { width: Math.max(MIN_W, snap(active.origW + dx)), height: Math.max(MIN_H, snap(active.origH + dy)) },
        active.token,
      );
    }
  };

  const endGesture = (event: ReactPointerEvent<HTMLElement>) => {
    if (!gesture.current) return;
    event.stopPropagation();
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId);
    }
    gesture.current = null;
    onCommit?.();
  };

  return (
    <section
      aria-label={note.title || t('notes.untitled')}
      data-note-color={color}
      style={{
        transform: `translate(${note.x}px, ${note.y}px)`,
        width: note.width,
        height: note.height,
      }}
      className={cx(
        'wf-note nodrag nopan group absolute left-0 top-0 flex flex-col rounded-xl border',
        readOnly ? 'pointer-events-none' : 'pointer-events-auto',
      )}
    >
      <div
        onPointerDown={e => startGesture('move', e)}
        onPointerMove={moveGesture}
        onPointerUp={endGesture}
        onPointerCancel={endGesture}
        className={cx(
          'wf-note-header flex shrink-0 items-center gap-1.5 rounded-t-xl border-b px-2.5 py-1.5',
          !readOnly && 'cursor-grab active:cursor-grabbing',
        )}
      >
        {!readOnly && <GripHorizontal size={13} aria-hidden className="shrink-0 text-dim" />}
        {readOnly ? (
          <p className="m-0 min-w-0 flex-1 truncate text-xs font-semibold text-fg">
            {note.title || t('notes.untitled')}
          </p>
        ) : (
          <input
            aria-label={t('notes.titleLabel')}
            value={note.title ?? ''}
            maxLength={limits.noteTitleMax}
            placeholder={t('notes.titlePlaceholder')}
            onPointerDown={e => e.stopPropagation()}
            onKeyDown={e => e.stopPropagation()}
            onChange={e => onChange?.({ title: e.target.value }, `note-title-${note.id}`)}
            onBlur={() => onCommit?.()}
            className="nodrag nopan min-w-0 flex-1 bg-transparent text-xs font-semibold text-fg outline-none placeholder:text-dim"
          />
        )}
        {!readOnly && (
          <div
            className="flex shrink-0 items-center gap-1 opacity-0 transition-opacity group-hover:opacity-100 group-focus-within:opacity-100"
            onPointerDown={e => e.stopPropagation()}
          >
            {NOTE_COLORS.map(swatch => (
              <button
                key={swatch}
                type="button"
                aria-label={t(`notes.color.${swatch}`)}
                aria-pressed={color === swatch}
                onClick={() => { onChange?.({ color: swatch }); onCommit?.(); }}
                className={cx(
                  'size-3 rounded-full transition-transform hover:scale-125',
                  colorSwatch[swatch],
                  color === swatch && 'ring-1 ring-fg ring-offset-1 ring-offset-panel',
                )}
              />
            ))}
            <IconButton
              tone="danger"
              label={t('notes.delete')}
              className="!size-5"
              onClick={() => onDelete?.()}
            >
              <Trash2 size={11} aria-hidden />
            </IconButton>
          </div>
        )}
      </div>

      <div className="min-h-0 flex-1 p-2.5">
        {readOnly ? (
          note.text ? (
            <p className="m-0 whitespace-pre-wrap break-words text-xs leading-5 text-muted">{note.text}</p>
          ) : null
        ) : (
          <textarea
            aria-label={t('notes.textLabel')}
            value={note.text ?? ''}
            maxLength={limits.noteTextMax}
            placeholder={t('notes.textPlaceholder')}
            onPointerDown={e => e.stopPropagation()}
            onKeyDown={e => e.stopPropagation()}
            onChange={e => onChange?.({ text: e.target.value }, `note-text-${note.id}`)}
            onBlur={() => onCommit?.()}
            className="nodrag nopan h-full w-full resize-none bg-transparent text-xs leading-5 text-muted outline-none placeholder:text-dim"
          />
        )}
      </div>

      {!readOnly && (
        <div
          role="separator"
          aria-label={t('notes.resize')}
          onPointerDown={e => startGesture('resize', e)}
          onPointerMove={moveGesture}
          onPointerUp={endGesture}
          onPointerCancel={endGesture}
          className="nodrag nopan absolute bottom-0 right-0 size-4 cursor-nwse-resize opacity-40 transition-opacity hover:opacity-100"
        >
          <svg viewBox="0 0 12 12" className="size-full text-dim" aria-hidden>
            <path d="M11 5L5 11M11 8.5L8.5 11" stroke="currentColor" strokeWidth="1.25" strokeLinecap="round" />
          </svg>
        </div>
      )}
    </section>
  );
}

/**
 * Visual group/annotation boxes rendered inside React Flow's viewport behind nodes and edges.
 * Notes never affect execution or bump workflow versions.
 */
export function NotesLayer({ notes, readOnly, onChangeNote, onCommitNote, onDeleteNote }: NotesLayerProps) {
  const { zoom } = useViewport();
  if (notes.length === 0) return null;
  return (
    <ViewportPortal>
      <div className="wf-notes-portal pointer-events-none absolute left-0 top-0">
        {notes.map(note => (
          <NoteBox
            key={note.id}
            note={note}
            zoom={zoom}
            readOnly={readOnly}
            onChange={onChangeNote ? (patch, coalesceKey) => onChangeNote(note.id, patch, coalesceKey) : undefined}
            onCommit={onCommitNote}
            onDelete={onDeleteNote ? () => onDeleteNote(note.id) : undefined}
          />
        ))}
      </div>
    </ViewportPortal>
  );
}
