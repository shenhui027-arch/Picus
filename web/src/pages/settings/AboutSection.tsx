import { useSystemInfo } from '../../lib/session';
import { EmptyState, Panel } from '../../ui';

/** What this installation is: product version, site name and the time zone times are shown in. */
export function AboutSection() {
  const info = useSystemInfo();
  return (
    <Panel title="关于这套平台">
      {info.isPending && <EmptyState title="正在读取系统信息" />}
      {info.isError && <EmptyState tone="bad" title="系统信息读取失败">{info.error.message}</EmptyState>}
      {info.data && (
        <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-6 gap-y-2 px-4 py-3.5 text-[13px]">
          <dt className="text-muted">产品</dt><dd>啄木鸟 {info.data.name}</dd>
          <dt className="text-muted">版本</dt><dd className="font-mono text-xs leading-[22px]">{info.data.version}</dd>
          <dt className="text-muted">站点</dt><dd>{info.data.site.name}</dd>
          <dt className="text-muted">显示时区</dt><dd>{info.data.site.timezone}</dd>
        </dl>
      )}
    </Panel>
  );
}
