import type { MapComponent } from './api';
import { badgeShape, componentAbbr, tierTokens, tierTone } from './visual';

/**
 * 24px SVG type badge (§4.3): type is conveyed by silhouette + 2-letter catalog abbr,
 * redundantly tinted by low-chroma tier identification tokens (`fg` stroke/text, `soft` fill).
 */
export function ComponentBadge({
  component,
  className = '',
}: {
  component: Pick<MapComponent, 'kind' | 'family' | 'abbr' | 'tier' | 'role' | 'name'>;
  className?: string;
}) {
  const shape = badgeShape(component);
  const abbr = componentAbbr(component);
  const tone = tierTone(component);
  const tokens = tierTokens(tone);

  return (
    <span
      aria-hidden
      data-tier-tone={tone}
      className={`relative grid size-6 shrink-0 place-items-center ${className}`}
    >
      {shape === 'service' && (
        <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
          <polygon
            points="12,2.5 20.2,7.25 20.2,16.75 12,21.5 3.8,16.75 3.8,7.25"
            fill={tokens.soft}
            stroke={tokens.fg}
            strokeWidth="1.5"
            strokeLinejoin="round"
          />
          <circle cx="12" cy="12" r="2.2" fill={tokens.fg} opacity="0.75" />
        </svg>
      )}
      {shape === 'gateway' && (
        component.kind === 'middleware' ? (
          <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
            <rect
              x="1.5"
              y="1.5"
              width="21"
              height="21"
              rx="7"
              fill={tokens.soft}
              stroke={tokens.fg}
              strokeWidth="1.5"
            />
            <text
              x="12"
              y="12.5"
              textAnchor="middle"
              dominantBaseline="central"
              fill={tokens.fg}
              fontSize="9.5"
              fontWeight="600"
              fontFamily="var(--font-mono)"
            >
              {abbr}
            </text>
          </svg>
        ) : (
          <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
            <rect
              x="1.5"
              y="1.5"
              width="21"
              height="21"
              rx="7"
              fill={tokens.soft}
              stroke={tokens.fg}
              strokeWidth="1.5"
            />
            <path
              d="M5.5 12h4.2l2.8-3.5h4.5M9.7 12l2.8 3.5h4.5M15.3 6.5 17.5 8.5l-2.2 2M15.3 13.5 17.5 15.5l-2.2 2"
              stroke={tokens.fg}
              strokeWidth="1.4"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
        )
      )}
      {shape === 'database' && (
        <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
          <path
            d="M4.5 5.8v12.4c0 1.44 3.36 2.6 7.5 2.6s7.5-1.16 7.5-2.6V5.8Z"
            fill={tokens.soft}
            stroke={tokens.fg}
            strokeWidth="1.4"
          />
          <ellipse cx="12" cy="5.8" rx="7.5" ry="2.6" fill={tokens.soft} stroke={tokens.fg} strokeWidth="1.4" />
          <text
            x="12"
            y="14"
            textAnchor="middle"
            dominantBaseline="central"
            fill={tokens.fg}
            fontSize="9"
            fontWeight="600"
            fontFamily="var(--font-mono)"
          >
            {abbr}
          </text>
        </svg>
      )}
      {shape === 'middleware' && (
        <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
          <rect
            x="1.5"
            y="1.5"
            width="21"
            height="21"
            rx="7"
            fill={tokens.soft}
            stroke={tokens.fg}
            strokeWidth="1.5"
          />
          <text
            x="12"
            y="12.5"
            textAnchor="middle"
            dominantBaseline="central"
            fill={tokens.fg}
            fontSize="9.5"
            fontWeight="600"
            fontFamily="var(--font-mono)"
          >
            {abbr}
          </text>
        </svg>
      )}
      {shape === 'external' && (
        <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
          <circle
            cx="12"
            cy="12"
            r="9"
            fill={tokens.soft}
            stroke={tokens.fg}
            strokeWidth="1.4"
            strokeDasharray="2.5 2"
          />
          <ellipse cx="12" cy="12" rx="4" ry="8.4" stroke={tokens.fg} strokeWidth="1.2" opacity="0.7" />
          <line x1="3.5" y1="12" x2="20.5" y2="12" stroke={tokens.fg} strokeWidth="1.2" opacity="0.7" />
        </svg>
      )}
    </span>
  );
}

/** Compact user glyph for the entry traffic capsule. */
export function UserBadge() {
  return (
    <svg aria-hidden width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
      <circle cx="12" cy="8" r="4" />
      <path d="M5 20a7 7 0 0 1 14 0" />
    </svg>
  );
}
