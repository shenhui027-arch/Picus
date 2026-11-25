import type { MapComponent } from './api';
import { badgeShape, componentAbbr } from './visual';

/**
 * 24px SVG type badge (§4.3): type is conveyed by silhouette + 2-letter catalog abbr,
 * never by hue, keeping color reserved for health status and selection.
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

  return (
    <span
      aria-hidden
      className={`relative grid size-6 shrink-0 place-items-center text-muted ${className}`}
    >
      {shape === 'service' && (
        <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
          <polygon
            points="12,2.5 20.2,7.25 20.2,16.75 12,21.5 3.8,16.75 3.8,7.25"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeLinejoin="round"
          />
          <circle cx="12" cy="12" r="2.2" fill="currentColor" opacity="0.65" />
        </svg>
      )}
      {shape === 'gateway' && (
        component.kind === 'middleware' ? (
          <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
            <rect
              x="3.5"
              y="3.5"
              width="17"
              height="17"
              rx="5"
              stroke="currentColor"
              strokeWidth="1.5"
            />
            <text
              x="12"
              y="12.5"
              textAnchor="middle"
              dominantBaseline="central"
              fill="currentColor"
              fontSize="9.5"
              fontWeight="600"
              fontFamily="var(--font-mono)"
            >
              {abbr}
            </text>
          </svg>
        ) : (
          <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
            <path
              d="M4 12h6l4-5h5M10 12l4 5h5M16.5 4.5 19.5 7l-3 2.5M16.5 14.5 19.5 17l-3 2.5"
              stroke="currentColor"
              strokeWidth="1.5"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
        )
      )}
      {shape === 'database' && (
        <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
          <ellipse cx="12" cy="5.8" rx="7.5" ry="2.6" stroke="currentColor" strokeWidth="1.4" />
          <path
            d="M4.5 5.8v12.4c0 1.44 3.36 2.6 7.5 2.6s7.5-1.16 7.5-2.6V5.8"
            stroke="currentColor"
            strokeWidth="1.4"
          />
          <text
            x="12"
            y="14"
            textAnchor="middle"
            dominantBaseline="central"
            fill="currentColor"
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
            x="3"
            y="3"
            width="18"
            height="18"
            rx="5"
            stroke="currentColor"
            strokeWidth="1.5"
          />
          <text
            x="12"
            y="12.5"
            textAnchor="middle"
            dominantBaseline="central"
            fill="currentColor"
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
            r="8.5"
            stroke="currentColor"
            strokeWidth="1.4"
            strokeDasharray="2.5 2"
          />
          <ellipse cx="12" cy="12" rx="4" ry="8.2" stroke="currentColor" strokeWidth="1.2" opacity="0.7" />
          <line x1="4" y1="12" x2="20" y2="12" stroke="currentColor" strokeWidth="1.2" opacity="0.7" />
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
