import { useState } from 'react';
import { Link } from 'react-router';
import { useMe, useSystemInfo } from '../../lib/session';
import { Button, EmptyState, Panel } from '../../ui';
import { useCreateEnrollmentToken, useDevices } from './api';
import { formatTime } from './format';

const PLACEHOLDER = '[一次性令牌]';

/** Enrollment of new machines: the install command with a one-time token, and a count of what is already enrolled. */
export function EdgeSection() {
  const me = useMe();
  const info = useSystemInfo();
  const devices = useDevices();
  const create = useCreateEnrollmentToken();
  const [copy, setCopy] = useState<'idle' | 'done' | 'failed'>('idle');
  const isAdmin = me.data?.role === 'admin';
  // The token lives in the mutation result only: never in the URL, storage or logs.
  const issued = create.data;
  const origin = window.location.origin;
  const insecure = window.location.protocol === 'http:';
  const command = `curl -fsSL ${origin}/api/v1/devices/edge/install.sh | sudo sh -s -- --server ${origin} --token ${issued?.token ?? PLACEHOLDER}${insecure ? ' --insecure' : ''}`;

  const copyCommand = async () => {
    try {
      await navigator.clipboard.writeText(command);
      setCopy('done');
      window.setTimeout(() => setCopy('idle'), 2000);
    } catch {
      setCopy('failed');
    }
  };
  const generate = () => {
    setCopy('idle');
    create.mutate();
  };

  const online = devices.data?.items.filter(device => device.status === 'online').length ?? 0;

  return (
    <div className="flex flex-col gap-4">
      <Panel title="接入新机器">
        <div className="flex flex-col gap-3 px-4 py-3.5">
          <p className="text-[13px] leading-5 text-muted">在目标机器上运行下面这条命令。Edge 只主动连到平台，不需要在机器上开任何入站端口。</p>
          {insecure && (
            <div role="note" className="flex flex-col gap-1 rounded-lg border border-warn bg-warn-soft px-3 py-2.5 text-[13px] leading-5 text-warn">
              <p className="font-semibold">这个平台现在通过 HTTP 提供</p>
              <p>Edge 的长期凭据和上报的数据会在网络上明文传输，同一网络里的人可以截获凭据并冒充这台机器。命令里的 --insecure 就是让 Edge 接受这种连接。只应在可信的内网演示里这样用，正式使用请先给平台配置 HTTPS。</p>
            </div>
          )}
          <pre tabIndex={0} aria-label="安装命令" className="whitespace-pre-wrap break-all rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{command}</pre>
          <p className="text-xs text-dim">安装脚本支持使用 systemd 的 Linux（x86_64、aarch64）。</p>
          {issued && (
            <p role="status" className="text-[13px] leading-5">令牌只能使用一次，{formatTime(issued.expires_at, info.data?.site.timezone)} 前有效。离开这个页面后不会再显示。</p>
          )}
          {copy === 'failed' && <p role="alert" className="text-[13px] text-warn">浏览器不允许自动复制，请手动选中上面的命令复制。</p>}
          {create.isError && <p role="alert" className="text-[13px] text-bad">{create.error.message}</p>}
          {me.data && !isAdmin && <p className="text-[13px] text-muted">只有管理员可以接入新机器</p>}
          {isAdmin && (
            <div className="flex flex-wrap gap-2">
              <Button variant="primary" disabled={create.isPending} onClick={generate}>{create.isPending ? '正在生成' : issued ? '重新生成令牌' : '生成一次性令牌'}</Button>
              {issued && <Button onClick={() => void copyCommand()}>{copy === 'done' ? '已复制' : '复制命令'}</Button>}
            </div>
          )}
        </div>
      </Panel>

      <Panel title="已接入的机器" actions={<Link to="/devices" className="text-[13px] font-semibold text-accent-fg">查看全部设备</Link>}>
        {devices.isPending && <EmptyState title="正在读取设备列表" />}
        {devices.isError && !devices.data && (
          <EmptyState tone="bad" title="设备列表读取失败" action={<Button onClick={() => void devices.refetch()}>重试</Button>}>{devices.error.message}</EmptyState>
        )}
        {devices.data && <p className="px-4 py-3.5 text-[13px]">共 {devices.data.total} 台，在线 {online} 台</p>}
      </Panel>
    </div>
  );
}
