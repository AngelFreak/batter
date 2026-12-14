import { RTCVideo } from './rtc-video';
import { getToken } from './auth';
import { Reconnector } from './reconnect';
import { parsePacketHeader } from './scrcpy-packet';

const WS_BASE_URL = process.env.NEXT_PUBLIC_WS_URL || "";

export class DeviceVideoPlayer {
  private canvas: HTMLCanvasElement;
  private ctx: CanvasRenderingContext2D;
  private ws: WebSocket | null = null;
  private decoder: VideoDecoder | null = null;
  private sps: Uint8Array | null = null;
  private pps: Uint8Array | null = null;
  private configured = false;
  private pendingAcks = 0;
  private pendingFrame: VideoFrame | null = null;
  private paint: number | null = null;
  private frameCount = 0;
  private lastFpsTime = 0;
  private _fps = 0;
  private onFpsUpdate: ((fps: number) => void) | null = null;
  private onStatusChange: ((status: string) => void) | null = null;
  private serial = "";
  private stopped = true;
  private beforeReconnect: (() => Promise<unknown>) | null = null;
  private reconnector = new Reconnector(() => void this.reopen());

  private rtc: RTCVideo | null = null;
  private fallback = false;
  private generation = 0;

  // Only the focused viewer opts in. Grid previews use the lighter socket.
  constructor(canvas: HTMLCanvasElement, private transport?: (label: string) => void) {
    this.canvas = canvas;
    const ctx = canvas.getContext("2d", { desynchronized: true });
    if (!ctx) throw new Error("Failed to get 2d context");
    this.ctx = ctx;
  }

  get fps(): number {
    return this._fps;
  }

  setOnFpsUpdate(cb: (fps: number) => void) {
    this.onFpsUpdate = cb;
  }

  setOnStatusChange(cb: (status: string) => void) {
    this.onStatusChange = cb;
  }

  /**
   * Hook awaited before each reconnect attempt, e.g. to restart the device
   * session after a backend restart (the video endpoint 404s without one).
   * Errors are ignored; the attempt proceeds and backs off if it fails.
   */
  setBeforeReconnect(fn: () => Promise<unknown>) {
    this.beforeReconnect = fn;
  }

  /** Stream video for serial, reconnecting with backoff until disconnect(). */
  connect(serial: string) {
    this.serial = serial;
    this.fallback = false;
    this.stopped = false;
    this.reconnector.reset();
    this.open();
  }

  private async reopen() {
    const generation = this.generation;
    if (this.beforeReconnect) {
      try {
        await this.beforeReconnect();
      } catch {
        // proceed; a failed attempt just backs off further
      }
    }
    if (!this.stopped && generation === this.generation) this.open();
  }

  private videoURL() {
    const token = getToken();
    const base =
      WS_BASE_URL ||
      `${window.location.protocol === "https:" ? "wss:" : "ws:"}//${window.location.host}`;
    return `${base}/ws/device/${encodeURIComponent(this.serial)}/video?token=${encodeURIComponent(token || '')}`;
  }

  private get supportsRTC() {
    return !!this.transport &&
      typeof RTCPeerConnection !== 'undefined' && typeof HTMLVideoElement !== 'undefined' &&
      typeof HTMLVideoElement.prototype.requestVideoFrameCallback === 'function';
  }

  get canRetryRTC() {
    return this.supportsRTC && this.fallback && !this.rtc && this.ws?.readyState === WebSocket.OPEN;
  }

  // Keep the working socket and its decoder until a fresh UDP picture
  // is ready. A failed retry leaves the existing stream alone.
  retryRTC() {
    if (this.canRetryRTC && this.tryRTC()) this.transport?.('WebSocket · trying WebRTC');
  }

  private tryRTC(): boolean {
    if (!this.supportsRTC) return false;
    let playing = false;
    const report = (details: string, rate: number) => {
      if (!playing) return;
      const label = rate ? `WebRTC · ${rate / 1000} kbps target` : 'WebRTC';
      this.transport?.(details ? `${label} · ${details}` : label);
    };
    try {
      this.rtc = new RTCVideo(this.videoURL() + '&rtc=1', (video, now, rate) => {
        if (!playing) {
          this.fallback = false;
          const previous = this.ws;
          this.ws = null;
          previous?.close();
          this.resetDecoder();
          this.reconnector.reset();
          playing = true;
          report('', rate);
          this.onStatusChange?.('streaming');
        }
        this.draw(video, video.videoWidth, video.videoHeight, now);
      }, (restart) => {
        this.rtc = null;
        if (this.ws) {
          this.transport?.('WebSocket');
          return;
        }
        this.resetDecoder();
        if (restart) {
          this.onStatusChange?.('reconnecting');
          this.reconnector.schedule();
        } else {
          this.fallback = true;
          this.open();
        }
      }, report);
      return true;
    } catch {
      return false;
    }
  }

  private open() {
    this.onStatusChange?.("connecting");
    if (!this.fallback && this.tryRTC()) return;

    this.fallback = true;
    const url = this.videoURL();
    const ws = new WebSocket(url + '&flow=1');
    this.ws = ws;
    ws.binaryType = "arraybuffer";

    // Handlers ignore events from sockets that have since been replaced.
    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.transport?.("WebSocket");
      this.onStatusChange?.("connected");
      this.initDecoder();
    };

    ws.onmessage = (event) => {
      if (this.ws !== ws) return;
      this.reconnector.reset();
      this.handleVideoMessage(event.data as ArrayBuffer);
      this.pendingAcks++;
      this.acknowledge();
    };

    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.rtc?.close();
      this.rtc = null;
      this.resetDecoder();
      // Sessions restart on quality changes and backend restarts, which
      // closes the stream; reconnect rather than leave a frozen frame.
      this.onStatusChange?.("reconnecting");
      this.reconnector.schedule();
    };

    ws.onerror = () => {
      if (this.ws !== ws) return;
      this.onStatusChange?.("error");
    };
  }

  private initDecoder() {
    // Browsers only expose WebCodecs on secure pages (HTTPS or localhost).
    const secure = window.isSecureContext;
    if (!("VideoDecoder" in window)) {
      this.onStatusChange?.(secure ? "unsupported" : "needs-https");
      return;
    }

    const decoder = new VideoDecoder({
      output: (frame) => {
        if (this.decoder !== decoder) frame.close();
        else this.handleFrame(frame);
      },
      error: (err) => {
        if (this.decoder !== decoder) return;
        console.error("VideoDecoder error:", err);
        this.configured = false;
        this.onStatusChange?.("decoder-error");
        this.acknowledge();
      },
    });
    this.decoder = decoder;
    decoder.ondequeue = () => {
      if (this.decoder === decoder) this.acknowledge();
    };
  }

  // Withhold credit during a decoder stall. The server bounds flight
  // across proxies and keeps the H.264 dependency chain intact.
  private acknowledge() {
    if (this.ws?.readyState !== WebSocket.OPEN) return;
    if (this.decoder?.state === "configured" && this.decoder.decodeQueueSize >= 4) return;
    while (this.pendingAcks > 0) {
      this.ws.send("a");
      this.pendingAcks--;
    }
  }

  private handleVideoMessage(data: ArrayBuffer) {
    const header = parsePacketHeader(data);
    if (!header || !this.decoder) return;
    const payload = new Uint8Array(data, 12);
    if (header.config) {
      this.parseConfigPacket(payload);
      this.configured = false;
      return;
    }

    if (!this.sps || this.sps.length < 4 || !this.pps) return;
    if (!this.configured && !header.key) return;
    try {
      if (!this.configured) {
        if (this.decoder.state === "closed") this.initDecoder();
        const profile = Array.from(this.sps.subarray(1, 4), b => b.toString(16).padStart(2, '0')).join('');
        // Omitting description selects Annex B. Only keyframes need a
        // prefix; deltas go straight from the socket to WebCodecs.
        this.decoder.configure({ codec: 'avc1.' + profile, optimizeForLatency: true });
        this.configured = true;
        this.onStatusChange?.("streaming");
      }

      let bytes = payload;
      if (header.key) {
        const prefix = 8 + this.sps.length + this.pps.length;
        bytes = new Uint8Array(prefix + payload.length);
        bytes.set([0, 0, 0, 1]);
        bytes.set(this.sps, 4);
        bytes.set([0, 0, 0, 1], 4 + this.sps.length);
        bytes.set(this.pps, 8 + this.sps.length);
        bytes.set(payload, prefix);
      }
      const chunk: EncodedVideoChunkInit & { transfer: ArrayBuffer[] } = {
        type: header.key ? "key" : "delta",
        timestamp: header.pts,
        data: bytes,
        transfer: [bytes.buffer],
      };
      this.decoder.decode(new EncodedVideoChunk(chunk));
    } catch (err) {
      this.configured = false;
      this.onStatusChange?.("decoder-error");
      console.debug("decode error:", err);
    }
  }

  private parseConfigPacket(data: Uint8Array) {
    const nalus = this.findNALUs(data);

    for (const nalu of nalus) {
      const naluType = nalu[0] & 0x1f;
      if (naluType === 7) {
        this.sps = nalu;
      } else if (naluType === 8) {
        this.pps = nalu;
      }
    }
  }

  private findNALUs(data: Uint8Array): Uint8Array[] {
    const nalus: Uint8Array[] = [];
    let i = 0;

    while (i < data.length) {
      let startCodeLen = 0;
      if (
        i + 3 < data.length &&
        data[i] === 0 &&
        data[i + 1] === 0 &&
        data[i + 2] === 0 &&
        data[i + 3] === 1
      ) {
        startCodeLen = 4;
      } else if (
        i + 2 < data.length &&
        data[i] === 0 &&
        data[i + 1] === 0 &&
        data[i + 2] === 1
      ) {
        startCodeLen = 3;
      }

      if (startCodeLen > 0) {
        const naluStart = i + startCodeLen;
        let naluEnd = data.length;
        for (let j = naluStart + 1; j < data.length - 2; j++) {
          if (
            data[j] === 0 &&
            data[j + 1] === 0 &&
            (data[j + 2] === 1 || (j + 3 < data.length && data[j + 2] === 0 && data[j + 3] === 1))
          ) {
            naluEnd = j;
            break;
          }
        }
        nalus.push(data.slice(naluStart, naluEnd));
        i = naluEnd;
      } else {
        i++;
      }
    }

    if (nalus.length === 0 && data.length > 0) {
      nalus.push(data);
    }

    return nalus;
  }

  // A TCP retransmission can deliver several frames in one refresh.
  // Decode all references but paint only the newest available picture.
  private handleFrame(frame: VideoFrame) {
    this.pendingFrame?.close();
    this.pendingFrame = frame;
    if (this.paint !== null) return;
    this.paint = requestAnimationFrame((now) => {
      this.paint = null;
      const frame = this.pendingFrame;
      this.pendingFrame = null;
      if (!frame) return;
      try {
        this.draw(frame, frame.displayWidth, frame.displayHeight, now);
      } finally {
        frame.close();
      }
    });
  }

  private draw(image: CanvasImageSource, width: number, height: number, now: number) {
    if (this.canvas.width !== width || this.canvas.height !== height) {
      this.canvas.width = width;
      this.canvas.height = height;
    }
    this.ctx.drawImage(image, 0, 0);
    if (!this.onFpsUpdate) return;
    if (!this.lastFpsTime) this.lastFpsTime = now;
    this.frameCount++;
    const elapsed = now - this.lastFpsTime;
    if (elapsed >= 1000) {
      this._fps = Math.round(this.frameCount * 1000 / elapsed);
      this.frameCount = 0;
      this.lastFpsTime = now;
      this.onFpsUpdate(this._fps);
    }
  }

  disconnect() {
    this.stopped = true;
    this.generation++;
    this.reconnector.cancel();
    this.rtc?.close();
    this.rtc = null;
    const ws = this.ws;
    this.ws = null;
    ws?.close();
    this.resetDecoder();
  }

  private resetDecoder() {
    if (this.paint !== null) cancelAnimationFrame(this.paint);
    this.paint = null;
    this.pendingFrame?.close();
    this.pendingFrame = null;
    this.pendingAcks = 0;
    this.frameCount = this.lastFpsTime = this._fps = 0;
    if (this.decoder && this.decoder.state !== "closed") {
      try {
        this.decoder.close();
      } catch {
        // Ignore close errors
      }
    }
    this.decoder = null;
    this.configured = false;
    this.sps = null;
    this.pps = null;
  }
}
