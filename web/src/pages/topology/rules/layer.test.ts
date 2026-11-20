import { describe, expect, it } from 'vitest';
import type { ComponentFamily, SnmpVendorProfile } from './api';
import { componentLayer, familyFromProcess, looksLikeMainClass, profileLayer } from './layer';

const kafka: ComponentFamily = {
  family: 'kafka', display: 'Kafka', kind: 'middleware', icon: 'queue', traits: [],
  match: { main_class: ['kafka.kafka'], process_with_suffix: ['kafka'], image: [] },
  ports: [{ port: 9092, use: 'client' }],
  roles: [{ role: 'broker', display: 'Broker', match: { process: [] }, ports: [{ port: 9092, use: 'client' }], required_port: 0 }],
};

describe('componentLayer', () => {
  it('writes only what the form adds over the layers below', () => {
    const form: ComponentFamily = {
      ...structuredClone(kafka),
      display: 'Kafka 集群',
      traits: ['proxy'],
      match: { ...kafka.match, main_class: ['kafka.kafka', 'Kafka.Kafka', 'io.acme.Broker'], image: ['bitnami/kafka*'] },
      ports: [...kafka.ports!, { port: 9999, use: '' }],
      roles: [
        { ...kafka.roles![0], display: 'Broker', ports: [...kafka.roles![0].ports!, { port: 9093, use: 'client' }] },
        { role: 'controller', display: '', match: {}, ports: [], required_port: 9094 },
      ],
    };
    expect(componentLayer(form, kafka, null)).toEqual({
      family: 'kafka',
      display: 'Kafka 集群',
      traits: ['proxy'],
      match: { main_class: ['io.acme.Broker'], image: ['bitnami/kafka*'] },
      ports: [{ port: 9999 }],
      roles: [{ role: 'broker', ports: [{ port: 9093, use: 'client' }] }, { role: 'controller', required_port: 9094 }],
    });
  });

  it('keeps fields the form does not edit from the console layer', () => {
    const layer = componentLayer(structuredClone(kafka), kafka, { family: 'kafka', aliases: ['kfk'], match: { image: ['old*'] } });
    expect(layer).toEqual({ family: 'kafka', aliases: ['kfk'] });
  });

  it('writes a new family whole, without empty parts', () => {
    expect(componentLayer({ family: 'acme', display: '', kind: 'middleware', icon: 'generic', traits: [], match: { process: ['acme-server'] }, ports: [{ port: 7400, use: '' }], roles: [] }, null, null))
      .toEqual({ family: 'acme', kind: 'middleware', icon: 'generic', match: { process: ['acme-server'] }, ports: [{ port: 7400 }] });
  });
});

describe('profileLayer', () => {
  const below: SnmpVendorProfile = {
    name: 'huawei', match: { sys_object_id: ['1.3.6.1.4.1.2011'], sys_descr: ['huawei'] }, device: { kind: 'network', subtypes: [{ subtype: 'firewall', sys_descr: ['firewall'] }] },
    tables: { interfaces: { columns: { descr: '1.3.6.1.2.1.2.2.1.2', speed: '1.3.6.1.2.1.2.2.1.5' }, enums: { oper_status: { 1: 'up' } } }, arp: { columns: { phys_address: '1.3.6.1.2.1.4.22.1.2' } } },
  };
  it('patches matches, device, columns, enum values and switched-off tables', () => {
    const form = structuredClone(below);
    form.match!.sys_descr!.push('vrp');
    form.device = { kind: 'network', default_subtype: 'switch', subtypes: [{ subtype: 'firewall', sys_descr: ['firewall', 'usg'] }, { subtype: 'router', sys_descr: ['ne40'] }] };
    form.tables!.interfaces.columns!.speed = '1.3.6.1.4.1.2011.5.25.1';
    form.tables!.interfaces.enums!.oper_status['7'] = 'up';
    form.tables!.arp.disabled = true;
    expect(profileLayer(form, below, null)).toEqual({
      name: 'huawei',
      match: { sys_descr: ['vrp'] },
      device: { default_subtype: 'switch', subtypes: [{ subtype: 'firewall', sys_descr: ['usg'] }, { subtype: 'router', sys_descr: ['ne40'] }] },
      tables: { interfaces: { columns: { speed: '1.3.6.1.4.1.2011.5.25.1' }, enums: { oper_status: { 7: 'up' } } }, arp: { disabled: true } },
    });
  });
  it('is only the key when nothing differs', () => {
    expect(profileLayer(structuredClone(below), below, null)).toEqual({ name: 'huawei' });
  });
});

describe('prefill helpers', () => {
  it('names a family from a process and tells main classes', () => {
    expect(familyFromProcess('/opt/acme/bin/Acme_Cache.Server')).toBe('server');
    expect(familyFromProcess('acme-cache-server')).toBe('acme-cache-server');
    expect(looksLikeMainClass('com.acme.billing.Main')).toBe(true);
    expect(looksLikeMainClass('billing.jar')).toBe(true);
    expect(looksLikeMainClass('redis-server')).toBe(false);
  });
});
