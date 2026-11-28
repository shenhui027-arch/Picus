import { describe, expect, it } from 'vitest';
import {
  buildObiDockerCommand,
  buildObiSystemdUnit,
  buildSdkSnippet,
  obiConfigPath,
  obiStatusMeta,
  obiTarballName,
  sdkLanguages,
} from './instrumentationApi';

const endpoint = 'http://10.0.0.5:4318';

describe('buildObiDockerCommand', () => {
  it('includes the endpoint, protocol, host namespaces, mounts, and config path', () => {
    const cmd = buildObiDockerCommand(endpoint);
    expect(cmd).toContain('docker run -d --name obi --pid=host --privileged');
    expect(cmd).toContain(`-v ${obiConfigPath}:${obiConfigPath}`);
    expect(cmd).toContain('-v /sys/kernel/tracing:/sys/kernel/tracing');
    expect(cmd).toContain('-v /sys/fs/cgroup:/sys/fs/cgroup');
    expect(cmd).toContain(`-e OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`);
    expect(cmd).toContain('-e OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf');
    expect(cmd).toContain(`otel/ebpf-instrument:v1.0.0 -config ${obiConfigPath}`);
  });
});

describe('buildObiSystemdUnit', () => {
  it('runs obi as root with endpoint, protocol, and config path', () => {
    const unit = buildObiSystemdUnit(endpoint);
    expect(unit).toContain('User=root');
    expect(unit).toContain(`Environment=OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`);
    expect(unit).toContain('Environment=OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf');
    expect(unit).toContain(`ExecStart=/usr/local/bin/obi -config ${obiConfigPath}`);
  });
});

describe('buildSdkSnippet', () => {
  it('builds the Java agent snippet with JAVA_TOOL_OPTIONS and OTEL variables', () => {
    const snippet = buildSdkSnippet('java', endpoint, '<order-service>');
    expect(snippet).toContain('JAVA_TOOL_OPTIONS=-javaagent:/path/opentelemetry-javaagent.jar');
    expect(snippet).toContain('OTEL_SERVICE_NAME=<order-service>');
    expect(snippet).toContain(`OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`);
    expect(snippet).toContain('OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf');
  });

  it('builds zero-code commands for Python and Node.js', () => {
    const py = buildSdkSnippet('python', endpoint);
    expect(py).toContain('opentelemetry-instrument');
    expect(py).toContain(`OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`);

    const node = buildSdkSnippet('node', endpoint);
    expect(node).toContain('--require @opentelemetry/auto-instrumentations-node/register');
    expect(node).toContain(`OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`);
  });

  it('includes the endpoint and http/protobuf protocol for every language', () => {
    for (const lang of sdkLanguages) {
      const snippet = buildSdkSnippet(lang, endpoint);
      expect(snippet).toContain(`OTEL_EXPORTER_OTLP_ENDPOINT=${endpoint}`);
      expect(snippet).toContain('OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf');
    }
  });
});

describe('obiStatusMeta', () => {
  it('maps running for both OBI and Beyla to ok tone', () => {
    expect(obiStatusMeta({ obi: 'running', running: 'obi' })).toEqual({
      tone: 'ok',
      labelKey: 'instrumentation.status.running',
      labelParams: { agent: 'OBI' },
      deployable: true,
    });
    expect(obiStatusMeta({ obi: 'running', running: 'beyla' })).toEqual({
      tone: 'ok',
      labelKey: 'instrumentation.status.running',
      labelParams: { agent: 'Beyla' },
      deployable: true,
    });
  });

  it('maps ready to ok tone and deployable', () => {
    expect(obiStatusMeta({ obi: 'ready', running: '' })).toEqual({
      tone: 'ok',
      labelKey: 'instrumentation.status.ready',
      deployable: true,
    });
  });

  it('maps no_propagation to warn tone with kernel_below_5_17 tooltip', () => {
    expect(obiStatusMeta({ obi: 'no_propagation', running: '', reason: 'kernel_below_5_17' })).toEqual({
      tone: 'warn',
      labelKey: 'instrumentation.status.no_propagation',
      tooltipKey: 'instrumentation.reasons.kernel_below_5_17',
      deployable: true,
    });
  });

  it('maps unsupported to neutral tone with reason key and not deployable', () => {
    expect(obiStatusMeta({ obi: 'unsupported', running: '', reason: 'no_btf' })).toEqual({
      tone: 'neutral',
      labelKey: 'instrumentation.status.unsupported',
      reasonKey: 'instrumentation.reasons.no_btf',
      deployable: false,
    });
    expect(obiStatusMeta({ obi: 'unsupported', running: '', reason: 'kernel_too_old' }).reasonKey).toBe(
      'instrumentation.reasons.kernel_too_old',
    );
    expect(obiStatusMeta({ obi: 'unsupported', running: '', reason: 'arch' }).reasonKey).toBe(
      'instrumentation.reasons.arch',
    );
  });

  it('maps unknown to neutral tone and not_reported fallback reason', () => {
    expect(obiStatusMeta({ obi: 'unknown', running: '' })).toEqual({
      tone: 'neutral',
      labelKey: 'instrumentation.status.unknown',
      reasonKey: 'instrumentation.reasons.not_reported',
      deployable: false,
    });
  });
});

describe('obiTarballName', () => {
  it('normalizes common Linux architectures for release archive names', () => {
    expect(obiTarballName('x86_64')).toBe('obi-v1.0.0-linux-amd64.tar.gz');
    expect(obiTarballName('aarch64')).toBe('obi-v1.0.0-linux-arm64.tar.gz');
    expect(obiTarballName('')).toBe('obi-v1.0.0-linux-amd64.tar.gz');
    expect(obiTarballName('arm64')).toBe('obi-v1.0.0-linux-arm64.tar.gz');
  });
});
