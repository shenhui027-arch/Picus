import { useQuery } from '@tanstack/react-query';
import { api } from '../../lib/api';
import type { Tone } from '../../ui';

export interface InstrumentationEndpoint {
  url: string;
  configured: boolean;
}

export interface InstrumentationApp {
  process: string;
  ports: number[];
}

export type ObiStatus = 'running' | 'ready' | 'no_propagation' | 'unsupported' | 'unknown';
export type ObiReason = 'no_btf' | 'kernel_too_old' | 'arch' | 'kernel_below_5_17' | 'not_reported';

export interface InstrumentationHost {
  device_id: number;
  name: string;
  kernel: string;
  arch: string;
  btf: boolean | null;
  running: 'obi' | 'beyla' | '';
  obi: ObiStatus;
  reason?: ObiReason;
  apps: InstrumentationApp[];
  obi_config: string;
}

export interface InstrumentationResult {
  endpoint: InstrumentationEndpoint;
  hosts: InstrumentationHost[];
}

export type SdkLanguage = 'java' | 'python' | 'node' | 'go' | 'dotnet' | 'generic';

export const sdkLanguages: SdkLanguage[] = ['java', 'python', 'node', 'go', 'dotnet', 'generic'];
export const obiConfigPath = '/etc/obi/obi.yaml';
export const obiVersion = 'v1.0.0';

export function fetchInstrumentation(): Promise<InstrumentationResult> {
  return api<InstrumentationResult>('/instrumentation');
}

export function useInstrumentation(enabled = true) {
  return useQuery({
    queryKey: ['telemetry', 'instrumentation'],
    queryFn: fetchInstrumentation,
    enabled,
    staleTime: 30_000,
    retry: false,
  });
}

export function buildSdkSnippet(
  lang: SdkLanguage,
  endpoint: string,
  servicePlaceholder = '<service-name>',
): string {
  switch (lang) {
    case 'java':
      return [
        'JAVA_TOOL_OPTIONS=-javaagent:/path/opentelemetry-javaagent.jar',
        `OTEL_SERVICE_NAME=${servicePlaceholder}`,
        `OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`,
        'OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf',
      ].join('\n');
    case 'python':
      return [
        `OTEL_SERVICE_NAME=${servicePlaceholder} \\`,
        `OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint} \\`,
        'OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf \\',
        'opentelemetry-instrument python app.py',
      ].join('\n');
    case 'node':
      return [
        `OTEL_SERVICE_NAME=${servicePlaceholder} \\`,
        `OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint} \\`,
        'OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf \\',
        'NODE_OPTIONS="--require @opentelemetry/auto-instrumentations-node/register" \\',
        'node app.js',
      ].join('\n');
    case 'go':
      return [
        `OTEL_SERVICE_NAME=${servicePlaceholder}`,
        `OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`,
        'OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf',
      ].join('\n');
    case 'dotnet':
      return [
        'export OTEL_DOTNET_AUTO_HOME=/opt/otel-dotnet-auto',
        '. "$OTEL_DOTNET_AUTO_HOME/instrument.sh"',
        `OTEL_SERVICE_NAME=${servicePlaceholder} \\`,
        `OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint} \\`,
        'OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf \\',
        'dotnet app.dll',
      ].join('\n');
    case 'generic':
      return [
        `OTEL_SERVICE_NAME=${servicePlaceholder}`,
        `OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`,
        'OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf',
      ].join('\n');
  }
}

export function buildObiSystemdUnit(endpoint: string, configPath = obiConfigPath): string {
  return [
    '[Unit]',
    'Description=OpenTelemetry eBPF Instrumentation (OBI)',
    'After=network-online.target',
    'Wants=network-online.target',
    '',
    '[Service]',
    'Type=simple',
    'User=root',
    `Environment=OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`,
    'Environment=OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf',
    `ExecStart=/usr/local/bin/obi -config ${configPath}`,
    'Restart=on-failure',
    'RestartSec=5s',
    '',
    '[Install]',
    'WantedBy=multi-user.target',
  ].join('\n');
}

export function buildObiDockerCommand(endpoint: string, configPath = obiConfigPath): string {
  return [
    'docker run -d --name obi --pid=host --privileged \\',
    `  -v ${configPath}:${configPath} \\`,
    '  -v /sys/kernel/tracing:/sys/kernel/tracing \\',
    '  -v /sys/fs/cgroup:/sys/fs/cgroup \\',
    `  -e OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint} \\`,
    '  -e OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf \\',
    `  otel/ebpf-instrument:${obiVersion} -config ${configPath}`,
  ].join('\n');
}

export function obiTarballName(arch: string): string {
  const normalized = arch === 'x86_64' || arch === '' ? 'amd64' : arch === 'aarch64' ? 'arm64' : arch;
  return `obi-${obiVersion}-linux-${normalized}.tar.gz`;
}

export interface ObiStatusBadge {
  tone: Tone;
  labelKey: string;
  labelParams?: Record<string, string>;
  reasonKey?: string;
  tooltipKey?: string;
  deployable: boolean;
}

export function obiStatusMeta(host: Pick<InstrumentationHost, 'obi' | 'running' | 'reason'>): ObiStatusBadge {
  switch (host.obi) {
    case 'running':
      return {
        tone: 'ok',
        labelKey: 'instrumentation.status.running',
        labelParams: { agent: host.running === 'beyla' ? 'Beyla' : 'OBI' },
        deployable: true,
      };
    case 'ready':
      return {
        tone: 'ok',
        labelKey: 'instrumentation.status.ready',
        deployable: true,
      };
    case 'no_propagation':
      return {
        tone: 'warn',
        labelKey: 'instrumentation.status.no_propagation',
        tooltipKey: 'instrumentation.reasons.kernel_below_5_17',
        deployable: true,
      };
    case 'unsupported':
      return {
        tone: 'neutral',
        labelKey: 'instrumentation.status.unsupported',
        reasonKey: host.reason ? `instrumentation.reasons.${host.reason}` : undefined,
        deployable: false,
      };
    case 'unknown':
      return {
        tone: 'neutral',
        labelKey: 'instrumentation.status.unknown',
        reasonKey: host.reason ? `instrumentation.reasons.${host.reason}` : 'instrumentation.reasons.not_reported',
        deployable: false,
      };
  }
}
