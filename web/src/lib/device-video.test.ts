import { test, beforeEach, afterEach, mock } from 'node:test';
import assert from 'node:assert/strict';
import { FakeWebSocket, installBrowserEnv, fakeCanvas, videoPacket } from './test-browser-env';

installBrowserEnv();
// eslint-disable-next-line @typescript-eslint/no-require-imports
const { DeviceVideoPlayer } = require('./device-video') as typeof import('./device-video');
// eslint-disable-next-line @typescript-eslint/no-require-imports
const { DeviceThumbnailPlayer } = require('./device-video-thumbnail') as typeof import('./device-video-thumbnail');

beforeEach(() => {
  FakeWebSocket.instances = [];
  mock.timers.enable({ apis: ['setTimeout'] });
});
afterEach(() => mock.timers.reset());

const sockets = () => FakeWebSocket.instances.length;
const last = () => FakeWebSocket.instances[FakeWebSocket.instances.length - 1];
const flush = () => new Promise<void>((r) => setImmediate(r));

for (const [name, Player] of [
  ['DeviceVideoPlayer', DeviceVideoPlayer],
  ['DeviceThumbnailPlayer', DeviceThumbnailPlayer],
] as const) {
  test(`${name} reconnects after the stream drops`, async () => {
    const p = new Player(fakeCanvas());
    const statuses: string[] = [];
    p.setOnStatusChange((s) => statuses.push(s));
    p.connect('A');
    last().open();
    last().drop();

    assert.ok(statuses.includes('reconnecting'), `statuses: ${statuses}`);
    assert.equal(sockets(), 1, 'reconnected without waiting');
    mock.timers.tick(30_000);
    await flush();
    assert.equal(sockets(), 2, 'did not reconnect');
    assert.match(last().url, /\/ws\/device\/A\/video\?token=tok&flow=1$/);
  });

  test(`${name} does not reconnect after disconnect()`, async () => {
    const p = new Player(fakeCanvas());
    p.connect('A');
    const ws = last();
    ws.open();
    p.disconnect();
    ws.drop(); // the close event arrives after disconnect()
    mock.timers.tick(60_000);
    await flush();
    assert.equal(sockets(), 1);
  });

  test(`${name} backs off while the server is down, and resets once video flows`, async () => {
    const p = new Player(fakeCanvas());
    p.connect('A');
    // Failed attempt i must wait at least 0.5s * 2^i (backoff grows).
    for (let i = 0; i < 4; i++) {
      last().drop();
      const before = sockets();
      const minDelay = 500 * 2 ** i;
      mock.timers.tick(minDelay - 1);
      await flush();
      assert.equal(sockets(), before, `attempt ${i + 1} retried before ${minDelay}ms`);
      mock.timers.tick(30_000);
      await flush();
    }
    // Recovered: data flows, then a later drop retries quickly again.
    last().open();
    last().message(videoPacket());
    last().drop();
    const before = sockets();
    mock.timers.tick(1000);
    await flush();
    assert.equal(sockets(), before + 1, 'backoff not reset after recovery');
  });
}

test('DeviceVideoPlayer runs beforeReconnect (e.g. restart the session) before reopening', async () => {
  const order: string[] = [];
  const p = new DeviceVideoPlayer(fakeCanvas());
  p.setBeforeReconnect(async () => {
    order.push('before');
  });
  p.connect('A');
  last().open();
  last().drop();
  const origCount = sockets();
  mock.timers.tick(30_000);
  await flush();
  order.push(sockets() > origCount ? 'reopened' : 'not-reopened');
  assert.deepEqual(order, ['before', 'reopened']);
});

test('a stale socket closing does not trigger an extra reconnect', async () => {
  const p = new DeviceVideoPlayer(fakeCanvas());
  p.connect('A');
  const first = last();
  first.open();
  first.drop();
  mock.timers.tick(30_000);
  await flush();
  last().open();
  first.drop(); // late duplicate close from the old socket
  mock.timers.tick(60_000);
  await flush();
  assert.equal(sockets(), 2);
});

for (const [secure, want] of [[false, 'needs-https'], [true, 'unsupported']] as const) {
  test(`without WebCodecs on a ${secure ? 'secure' : 'plain-HTTP'} page the player reports ${want}`, () => {
    const w = (globalThis as unknown as { window: { isSecureContext?: boolean } }).window;
    w.isSecureContext = secure;
    try {
      for (const Player of [DeviceVideoPlayer, DeviceThumbnailPlayer]) {
        const statuses: string[] = [];
        const p = new Player(fakeCanvas());
        p.setOnStatusChange((s) => statuses.push(s));
        p.connect('A');
        last().open();
        assert.ok(statuses.includes(want), `${Player.name}: ${statuses}`);
        p.disconnect();
      }
    } finally {
      delete w.isSecureContext;
    }
  });
}

test('Annex B playback bounds decoder backlog and paints the latest frame in a burst', () => {
  const chunks: { data: Uint8Array; timestamp: number }[] = [];
  let decoder!: Decoder;
  class Decoder {
    state = 'unconfigured';
    decodeQueueSize = 0;
    ondequeue?: () => void;
    constructor(public init: VideoDecoderInit) { decoder = this; }
    configure(config: VideoDecoderConfig) {
      assert.equal(config.codec, 'avc1.42001f');
      assert.equal(config.description, undefined);
      this.state = 'configured';
    }
    decode(chunk: typeof chunks[number]) {
      chunks.push(chunk);
      this.decodeQueueSize++;
    }
    close() { this.state = 'closed'; }
  }
  const g = globalThis as Record<string, unknown>;
  let paint: FrameRequestCallback | undefined;
  g.VideoDecoder = Decoder;
  Object.assign(window, { VideoDecoder: Decoder });
  g.EncodedVideoChunk = class { constructor(init: object) { Object.assign(this, init); } };
  g.requestAnimationFrame = (cb: FrameRequestCallback) => { paint = cb; return 1; };
  g.cancelAnimationFrame = () => { paint = undefined; };
  const canvas = fakeCanvas();
  const player = new DeviceVideoPlayer(canvas);
  const packet = (flag: number, pts: number, bytes: number[]) => {
    const data = new Uint8Array(12 + bytes.length);
    data[0] = flag;
    data[7] = pts;
    data.set(bytes, 12);
    last().message(data.buffer);
    return data.buffer;
  };
  const closed: number[] = [];
  const output = (width: number) => decoder.init.output({
    displayWidth: width, displayHeight: 768, close: () => { closed.push(width); },
  } as VideoFrame);
  try {
    player.connect('A');
    last().open();
    packet(0x40, 0, [0, 0, 1, 0x67, 0x42, 0, 31, 0, 0, 1, 0x68, 3]);
    packet(0, 1, [0, 0, 1, 0x41]); // wait for sync
    packet(0x20, 2, [0, 0, 1, 0x65]);
    const delta = packet(0, 3, [0, 0, 1, 0x41]);
    assert.deepEqual([...chunks[0].data], [0, 0, 0, 1, 0x67, 0x42, 0, 31, 0, 0, 0, 1, 0x68, 3, 0, 0, 1, 0x65]);
    assert.equal(chunks[1].data.buffer, delta);
    assert.equal(chunks[1].timestamp, 3);
    packet(0, 4, [0, 0, 1, 0x41]);
    packet(0, 5, [0, 0, 1, 0x41]);
    assert.equal(last().sent.length, 5);
    decoder.decodeQueueSize = 0;
    decoder.ondequeue?.();
    assert.deepEqual(last().sent, Array(6).fill('a'));
    output(300);
    output(320);
    assert.deepEqual(closed, [300]);
    paint!(100);
    assert.equal(canvas.width, 320);
    output(340);
    player.disconnect();
    assert.equal(paint, undefined);
    assert.deepEqual(closed, [300, 320, 340]);
  } finally {
    player.disconnect();
    Reflect.deleteProperty(window, 'VideoDecoder');
    for (const key of ['VideoDecoder', 'EncodedVideoChunk', 'requestAnimationFrame', 'cancelAnimationFrame']) delete g[key];
  }
});

test('focused video handles UDP timeout, session restart and teardown without parallel sockets', async () => {
  const g = globalThis as Record<string, unknown>;
  let closed = 0;
  class Peer {
    close() { closed++; }
  }
  class Video {
    requestVideoFrameCallback() { return 1; }
    pause() {}
  }
  g.RTCPeerConnection = Peer;
  g.HTMLVideoElement = Video;
  Object.assign(document, { createElement: () => new Video() });
  const labels: string[] = [];
  const player = new DeviceVideoPlayer(fakeCanvas(), (label) => labels.push(label));
  try {
    player.connect('A');
    assert.match(last().url, /&rtc=1$/);
    const signal = last();
    signal.open();
    mock.timers.tick(4000);
    assert.equal(closed, 1);
    assert.equal(sockets(), 2);
    assert.match(last().url, /&flow=1$/);
    last().open();
    assert.deepEqual(labels, ['WebSocket']);
    signal.drop();
    assert.equal(sockets(), 2);
    const working = last();
    assert.ok(player.canRetryRTC);
    player.retryRTC();
    player.retryRTC();
    assert.equal(sockets(), 3, 'only one probe at a time');
    assert.equal(working.readyState, FakeWebSocket.OPEN);
    mock.timers.tick(4000);
    assert.equal(working.readyState, FakeWebSocket.OPEN);
    assert.ok(player.canRetryRTC);
    assert.equal(labels.at(-1), 'WebSocket');
    player.disconnect();

    player.connect('A');
    const onclose = last().onclose as unknown as (e: { code: number }) => void;
    onclose({ code: 1012 });
    mock.timers.tick(1000);
    await flush();
    assert.equal(sockets(), 5);
    assert.match(last().url, /&rtc=1$/);
    player.disconnect();
    mock.timers.tick(10000);
    assert.equal(sockets(), 5);
    assert.equal(closed, 4);
  } finally {
    player.disconnect();
    delete g.RTCPeerConnection;
    delete g.HTMLVideoElement;
    Reflect.deleteProperty(document, 'createElement');
  }
});

test('live targets update on the same WebRTC peer, including during still frames', async () => {
  const g = globalThis as Record<string, unknown>;
  let draw!: (now: number) => void;
  class Peer {
    ontrack!: (event: object) => void;
    async setRemoteDescription() { this.ontrack({ track: {}, receiver: {} }); }
    async createAnswer() { return { type: 'answer' }; }
    async setLocalDescription() {}
    async getStats() {
      return new Map<string, object>([
        ['transport', { type: 'transport', selectedCandidatePairId: 'path' }],
        ['path', { currentRoundTripTime: 0.057 }],
      ]);
    }
    close() {}
  }
  class Video {
    requestVideoFrameCallback(cb: typeof draw) { draw = cb; return 1; }
    cancelVideoFrameCallback() {}
    async play() {}
    pause() {}
  }
  g.RTCPeerConnection = Peer;
  g.HTMLVideoElement = Video;
  g.MediaStream = class {};
  Object.assign(document, { createElement: () => new Video() });
  const labels: string[] = [];
  const player = new DeviceVideoPlayer(fakeCanvas(), (label) => labels.push(label));
  try {
    player.connect('A');
    const ws = last();
    ws.open();
    ws.message(JSON.stringify({ type: 'offer', bitrate: 1500000 }));
    const target = (bitrate: number) => ws.message(JSON.stringify({ type: 'bitrate', bitrate }));
    target(800000);
    await flush();
    assert.equal(labels.length, 0);
    draw(10);
    await flush();
    assert.equal(labels.at(-1), 'WebRTC · 800 kbps target · 57 ms RTT');
    target(400000);
    target(-1);
    assert.equal(labels.at(-1), 'WebRTC · 400 kbps target · 57 ms RTT');
    assert.deepEqual(ws.sent, [JSON.stringify({ type: 'answer' })]);
    assert.equal(sockets(), 1);
    player.disconnect();
    const count = labels.length;
    target(800000);
    assert.equal(labels.length, count);
  } finally {
    player.disconnect();
    for (const key of ['RTCPeerConnection', 'HTMLVideoElement', 'MediaStream']) delete g[key];
    Reflect.deleteProperty(document, 'createElement');
  }
});
