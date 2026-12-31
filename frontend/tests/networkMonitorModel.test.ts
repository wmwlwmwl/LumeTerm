import assert from 'node:assert/strict';
import test from 'node:test';
import {
  appendTrafficHistory,
  buildTrafficAxisScale,
  connectionSortFns,
  createTrafficHistory,
  defaultConnectionColWidths,
  getConnectionKey,
  HISTORY_SIZE,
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

test('流量历史为每个样本保存时间戳，追加与裁剪保持时间对齐', () => {
  const now = 1_700_000_000_000;
  const history = createTrafficHistory(now, 30);
  assert.equal(history.times.length, HISTORY_SIZE);
  assert.equal(history.times[0], now - (HISTORY_SIZE - 1) * 30_000);
  assert.equal(history.times[HISTORY_SIZE - 1], now);

  const next = appendTrafficHistory(history, 10, 20, now + 31_000);
  assert.equal(next.up.length, HISTORY_SIZE);
  assert.equal(next.down.length, HISTORY_SIZE);
  assert.equal(next.times.length, HISTORY_SIZE);
  assert.equal(next.times[0], history.times[1]);
  assert.equal(next.times[HISTORY_SIZE - 2], history.times[HISTORY_SIZE - 1]);
  assert.equal(next.times[HISTORY_SIZE - 1], now + 31_000);
  assert.equal(next.up[HISTORY_SIZE - 1], 10);
  assert.equal(next.down[HISTORY_SIZE - 1], 20);
});

test('流量纵轴按显示单位取整刻度，KB/s 位置与标签共用同一组刻度', () => {
  const mb = buildTrafficAxisScale(1500);
  assert.deepEqual(mb.labels, ['0 MB/s', '0.3 MB/s', '0.6 MB/s', '0.9 MB/s', '1.2 MB/s', '1.5 MB/s']);
  assert.equal(mb.ticks[mb.ticks.length - 1], 1.5 * 1024);
  assert.equal(mb.max, 1.5 * 1024);

  const mbLarge = buildTrafficAxisScale(5000);
  assert.deepEqual(mbLarge.labels, ['0 MB/s', '1 MB/s', '2 MB/s', '3 MB/s', '4 MB/s', '5 MB/s']);
  assert.equal(mbLarge.ticks[mbLarge.ticks.length - 1], 5 * 1024);

  const bytes = buildTrafficAxisScale(720 / 1024);
  assert.deepEqual(bytes.labels, ['0 B/s', '200 B/s', '400 B/s', '600 B/s', '800 B/s']);
  assert.equal(bytes.ticks[bytes.ticks.length - 1], 800 / 1024);
});
