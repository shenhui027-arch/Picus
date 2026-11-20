import { useLayoutEffect, useRef, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { bracketProblem, unknownTokens } from './form';

export interface PlaceholderHint {
  token: string;
  /** What it stands for, in the reader's language. */
  hint: string;
}

const lexer = /(\$[A-Za-z_][A-Za-z0-9_]*)|("(?:[^"\\]|\\.)*"?|'(?:[^'\\]|\\.)*'?|`[^`]*`?)|(\[[0-9a-z_$]+\])|(\b[a-z_]+(?=\s*\())/g;

/** The query, coloured: placeholders (unknown ones marked), strings, range windows and functions. */
function highlight(text: string, allowed: string[]): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  for (const m of text.matchAll(lexer)) {
    if (m.index > last) out.push(text.slice(last, m.index));
    const [whole, token, string, range, fn] = m;
    const key = m.index;
    if (token) {
      out.push(allowed.includes(token)
        ? <span key={key} className="rounded-sm bg-accent-soft text-accent-text">{token}</span>
        : <span key={key} className="text-bad underline decoration-bad decoration-wavy underline-offset-2">{token}</span>);
    } else if (string) out.push(<span key={key} className="text-ok">{whole}</span>);
    else if (range) out.push(<span key={key} className="text-warn">{whole}</span>);
    else if (fn) out.push(<span key={key} className="text-info">{whole}</span>);
    last = m.index + whole.length;
  }
  if (last < text.length) out.push(text.slice(last));
  // A trailing newline needs a character after it, or the mirror is a line short of the textarea.
  out.push('​');
  return out;
}

/**
 * A PromQL template field: one text box that grows with the query, coloured as it is typed, with the
 * placeholders it may use one click away and a syntax check per keystroke. Not a config editor: the
 * query is the one value here that is an expression.
 */
export function PromqlInput({ id, value, onChange, hints, disabled, error, describedBy, label }: {
  id?: string;
  value: string;
  onChange: (value: string) => void;
  hints: PlaceholderHint[];
  disabled?: boolean;
  /** A problem the server found; the local check is shown when there is none. */
  error?: string;
  describedBy?: string;
  label?: string;
}) {
  const { t } = useTranslation('telemetry');
  const area = useRef<HTMLTextAreaElement>(null);
  const mirror = useRef<HTMLPreElement>(null);
  const allowed = hints.map(h => h.token);
  const unknown = unknownTokens(value, allowed);
  const bracket = bracketProblem(value);
  const local = value.trim() === ''
    ? t('dialects.query.empty')
    : unknown.length ? t('dialects.query.unknown', { tokens: unknown.join(t('dialects.separator')) })
    : bracket ? t(`dialects.query.${bracket.kind}`, { char: bracket.char, column: bracket.at + 1 })
    : '';
  const problem = error || local;

  useLayoutEffect(() => {
    const el = area.current;
    if (!el) return;
    el.style.height = '0px';
    el.style.height = `${el.scrollHeight}px`;
  }, [value]);

  const insert = (token: string) => {
    const el = area.current;
    if (!el) return;
    const [start, end] = [el.selectionStart ?? value.length, el.selectionEnd ?? value.length];
    const next = value.slice(0, start) + token + value.slice(end);
    onChange(next);
    requestAnimationFrame(() => {
      el.focus();
      el.setSelectionRange(start + token.length, start + token.length);
    });
  };

  const text = 'whitespace-pre-wrap break-all px-3 py-2 font-mono text-[12.5px] leading-[20px]';
  return (
    <div className="flex flex-col gap-1.5">
      <div className={cx(
        'motion-fast relative rounded-lg border bg-code-bg transition-colors focus-within:border-accent-fg',
        problem ? 'border-bad/70' : 'border-line-strong hover:border-dim',
        disabled && 'opacity-60',
      )}>
        <pre ref={mirror} aria-hidden className={cx(text, 'pointer-events-none absolute inset-0 m-0 overflow-hidden text-code-fg')}>{highlight(value, allowed)}</pre>
        <textarea
          ref={area} id={id} value={value} disabled={disabled} spellCheck={false} rows={1} aria-label={label}
          aria-invalid={problem ? true : undefined} aria-describedby={describedBy}
          onChange={e => onChange(e.target.value)}
          onScroll={e => { if (mirror.current) mirror.current.scrollTop = e.currentTarget.scrollTop; }}
          className={cx(text, 'relative block w-full resize-none overflow-hidden bg-transparent outline-none focus-visible:outline-none text-transparent caret-fg selection:bg-mark selection:text-transparent disabled:cursor-not-allowed')}
        />
      </div>
      <div className="flex flex-wrap items-center gap-1">
        {hints.map(h => (
          <Tooltip key={h.token} content={h.hint}>
            <button type="button" disabled={disabled} onMouseDown={e => e.preventDefault()} onClick={() => insert(h.token)}
              className="motion-fast rounded-md border border-line px-1.5 font-mono text-[11.5px] leading-5 text-muted transition-[color,border-color,background-color,scale] hover:border-accent-fg/60 hover:bg-accent-soft hover:text-accent-text active:scale-95 disabled:pointer-events-none">
              {h.token}
            </button>
          </Tooltip>
        ))}
      </div>
      {problem && <p role="alert" className="ui-reveal m-0 text-xs leading-4 text-bad">{problem}</p>}
    </div>
  );
}
