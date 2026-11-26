import { Check, Copy, FileText } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { copyToClipboard } from '../../lib/clipboard';
import { Button, Panel, ToggleChips } from '../../ui';
import { cx } from '../../ui/cx';
import { MarkdownView } from '../knowledge/MarkdownView';
import { sortPackageFiles } from './model';

function formatFileContent(path: string, content: string): string {
  if (!path.endsWith('.json')) return content;
  try {
    return JSON.stringify(JSON.parse(content), null, 2);
  } catch {
    return content;
  }
}

export function PackageFilesTab({ files }: { files: Record<string, string> | null | undefined }) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'files' });
  const { t: tc } = useTranslation('common');
  const entries = useMemo(() => sortPackageFiles(files), [files]);
  const [selectedPath, setSelectedPath] = useState<string>(() => entries[0]?.[0] ?? '');
  const [markdownMode, setMarkdownMode] = useState<'rendered' | 'raw'>('rendered');
  const [copied, setCopied] = useState<'idle' | 'done' | 'failed'>('idle');

  const activeEntry = entries.find(([path]) => path === selectedPath) ?? entries[0];
  if (!activeEntry) {
    return (
      <Panel className="px-4 py-8 text-center text-[13px] text-muted">
        {t('empty')}
      </Panel>
    );
  }

  const [activePath, rawContent] = activeEntry;
  const formattedContent = formatFileContent(activePath, rawContent);
  const isMarkdown = activePath.toLowerCase().endsWith('.md');

  async function handleCopy() {
    const ok = await copyToClipboard(rawContent);
    setCopied(ok ? 'done' : 'failed');
    window.setTimeout(() => setCopied('idle'), 1800);
  }

  return (
    <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[240px_minmax(0,1fr)]">
      <Panel className="overflow-hidden">
        <ul className="m-0 flex list-none flex-col divide-y divide-panel-2 p-0">
          {entries.map(([path]) => {
            const active = path === activePath;
            return (
              <li key={path}>
                <button
                  type="button"
                  onClick={() => {
                    setSelectedPath(path);
                    setCopied('idle');
                  }}
                  className={cx(
                    'motion-fast flex w-full items-center gap-2 px-3.5 py-2.5 text-left font-mono text-xs transition-colors',
                    active ? 'bg-selected font-semibold text-accent-text' : 'text-muted hover:bg-panel-2/50 hover:text-fg',
                  )}
                >
                  <FileText size={13} aria-hidden className="shrink-0" />
                  <span className="min-w-0 truncate">{path}</span>
                </button>
              </li>
            );
          })}
        </ul>
      </Panel>

      <Panel
        title={<code className="font-mono text-xs font-semibold">{activePath}</code>}
        actions={
          <div className="flex items-center gap-2">
            {isMarkdown && (
              <ToggleChips<'rendered' | 'raw'>
                single
                aria-label={activePath}
                value={[markdownMode]}
                options={[
                  { value: 'rendered', label: t('rendered') },
                  { value: 'raw', label: t('raw') },
                ]}
                onChange={([next]) => setMarkdownMode(next)}
              />
            )}
            <Button size="sm" onClick={() => void handleCopy()}>
              {copied === 'done' ? <Check size={13} aria-hidden className="text-ok" /> : <Copy size={13} aria-hidden />}
              {copied === 'failed' ? tc('copyFailed') : t('copy')}
            </Button>
          </div>
        }
      >
        {isMarkdown && markdownMode === 'rendered' ? (
          <div className="max-h-[65vh] overflow-auto px-5 py-4 ui-scroll">
            <MarkdownView body={rawContent} />
          </div>
        ) : (
          <pre className="ui-scroll m-0 max-h-[65vh] overflow-auto bg-code-bg px-4 py-3 font-mono text-xs leading-5 text-code-fg whitespace-pre">
            {formattedContent}
          </pre>
        )}
      </Panel>
    </div>
  );
}
