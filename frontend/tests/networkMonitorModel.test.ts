import assert from 'node:assert/strict';
import test from 'node:test';
import {
  connectionSortFns,
  defaultConnectionColWidths,
  getConnectionKey,
  type NetworkConnection,
} from '../src/components/network/networkTypes.ts';

test('连接稳定标识只依赖 proto/pid/name/listenIP/port，不随流量与对端变化', () => {
  const base: NetworkConnection = {
    pid: 100, name: 'nginx', listenIP: '0.0.0.0', port: 8080, proto: 'tcp',
    connCount: 1, upload: 1, download: 2, peers: [{ ip: '1.2.3.4', port: 1234, proto: 'tcp' }],
  };
  const updated: NetworkConnection = {
    ...base,
    connCount: 2, upload: 99, download: 100, peers: [{ ip: '5.6.7.8', port: 4321, proto: 'tcp' }],
  };
  assert.equal(getConnectionKey(base), getConnectionKey(updated));
  assert.notEqual(getConnectionKey(base), getConnectionKey({ ...base, proto: 'udp' }));
  assert.notEqual(getConnectionKey(base), getConnectionKey({ ...base, port: 9090 }));
  assert.equal(getConnectionKey({ pid: 1, port: 53 }), 'tcp-1---*-53');
});

test('连接排序支持协议列，默认列宽包含协议列', () => {
  const tcp: NetworkConnection = { pid: 1, proto: 'tcp' };
  const udp: NetworkConnection = { pid: 2, proto: 'udp' };
  assert.ok(connectionSortFns.proto(tcp, udp) < 0);
  assert.ok(connectionSortFns.proto(udp, tcp) > 0);
  assert.equal(defaultConnectionColWidths.proto, 64);
});
