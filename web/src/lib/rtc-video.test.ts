import { test } from 'node:test';
import assert from 'node:assert/strict';
import { RTCMetrics } from './rtc-video';

function report(second: number, packets: number, lost: number, decoded: number, id = 'video') {
  const values = [
    { type: 'transport', selectedCandidatePairId: 'path' },
    { type: 'candidate-pair', id: 'path', currentRoundTripTime: 0.083 },
    { type: 'candidate-pair', id: 'other', currentRoundTripTime: 0.999 },
    { type: 'inbound-rtp', id, kind: 'video', timestamp: second * 1000, bytesReceived: packets * 1000,
      packetsReceived: packets, packetsLost: lost, jitter: 0.012, framesDecoded: decoded },
  ];
  return new Map(values.map((v) => [v.id, v])) as unknown as RTCStatsReport;
}

test('link measurements use the selected path and current interval only', () => {
  const m = new RTCMetrics();
  assert.equal(m.sample(report(1, 200, 80, 55)).details, '83 ms RTT');
  assert.equal(m.sample(report(3, 388, 92, 100)).details, '83 ms RTT · 752 kbps received · 6.0% loss · 12 ms jitter');
  assert.match(m.sample(report(4, 488, 90, 101)).details, /0.0% loss/);
  assert.equal(m.sample(report(6, 20, 2, 1, 'new')).details, '83 ms RTT');
  assert.equal(m.sample(new Map() as RTCStatsReport).details, '');
});

test('fallback needs ongoing video traffic and three intervals without decoder progress', () => {
  const m = new RTCMetrics();
  for (let t = 0; t < 10; t++) assert.equal(m.sample(report(t, 100, 0, 10)).stalled, false);
  for (let i = 1; i <= 5; i++) {
    assert.equal(m.sample(report(10 + i, 100 + i * 20, 0, i < 2 ? 10 : 11)).stalled, i === 5);
  }
  assert.equal(m.sample(report(16, 230, 0, 12)).stalled, false);
});
