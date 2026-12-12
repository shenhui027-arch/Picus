import { useEffect, useRef, useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { Button } from '../src/index';

export function Code({ text, file = '示例代码' }: { text: string; file?: string }) {
  const code = useRef<HTMLElement>(null);
  const [result, setResult] = useState('');
  useEffect(() => {
    if (!result) return;
    const timer = window.setTimeout(() => setResult(''), 2300);
    return () => clearTimeout(timer);
  }, [result]);

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setResult('已复制');
    } catch {
      if (!code.current) return;
      const range = document.createRange();
      range.selectNodeContents(code.current);
      window.getSelection()?.removeAllRanges();
      window.getSelection()?.addRange(range);
      setResult('已选中，请手动复制');
    }
  }
  return (
    <div className="guide-code">
      <div className="guide-code-bar">
        <span>{file}</span>
        <Button size="sm" variant="ghost" onClick={copy}>
          {result === '已复制' ? <Check size={14} /> : <Copy size={14} />}
          <span aria-live="polite">{result || '复制'}</span>
        </Button>
      </div>
      <pre tabIndex={0}><code ref={code}>{text}</code></pre>
    </div>
  );
}
