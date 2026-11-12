/** Joins class names, skipping falsy parts; enough for conditional classes without a helper library. */
export function cx(...parts: (string | false | null | undefined)[]): string {
  return parts.filter(Boolean).join(' ');
}
