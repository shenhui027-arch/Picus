import { useEffect, useState } from 'react';

/** Observes `<html data-theme>` for canvas libraries that need `'light' | 'dark'`. */
export function useColorMode(): 'dark' | 'light' {
  const read = (): 'dark' | 'light' =>
    typeof document !== 'undefined' && document.documentElement.getAttribute('data-theme') === 'light'
      ? 'light'
      : 'dark';
  const [mode, setMode] = useState<'dark' | 'light'>(read);
  useEffect(() => {
    if (typeof document === 'undefined') return undefined;
    const root = document.documentElement;
    const observer = new MutationObserver(() => setMode(read()));
    observer.observe(root, { attributes: true, attributeFilter: ['data-theme'] });
    setMode(read());
    return () => observer.disconnect();
  }, []);
  return mode;
}
