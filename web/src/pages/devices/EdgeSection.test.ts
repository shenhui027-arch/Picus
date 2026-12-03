import { expect, it } from 'vitest';
import { edgeCommandPrefix, edgeCommandServer } from './EdgeSection';

it('uses the configured platform, or waits for a reachable address on loopback consoles', () => {
  for (const origin of ['http://localhost:5280', 'http://127.42.0.1:5280', 'http://[::1]:5280', 'http://[::ffff:127.0.0.1]:5280', 'http://0.0.0.0:5280']) {
    const browser = new URL(origin);
    expect(edgeCommandServer(browser, '', '')).toBeNull();
    expect(edgeCommandServer(browser, '', origin)).toBeNull();
    expect(edgeCommandServer(browser, '', 'https://user:password@picus.example.com')).toBeNull();
    expect(edgeCommandServer(browser, '', 'https://picus.example.com:8443')?.origin).toBe('https://picus.example.com:8443');
    const configured = edgeCommandServer(browser, 'https://platform.example.com', 'http://other.example.com');
    expect(edgeCommandPrefix(configured!)).toBe(
      "curl -fsSLg 'https://platform.example.com/api/v1/devices/edge/install.sh' | sudo sh -s -- --server 'https://platform.example.com'",
    );
  }
  expect(edgeCommandServer(new URL('https://picus.example.com'), '', '')?.origin).toBe('https://picus.example.com');
  expect(edgeCommandServer(new URL('https://127.example.com'), '', '')?.origin).toBe('https://127.example.com');
  expect(edgeCommandServer(new URL('http://[::ffff:10.0.0.1]'), '', '')?.origin).toBe('http://[::ffff:a00:1]');
});
