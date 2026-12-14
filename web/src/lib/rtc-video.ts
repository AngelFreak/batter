// Browser counters are cumulative and belong to one inbound video stream.
// Use differences between samples so a bad minute doesn't mask recovery.
export class RTCMetrics {
  private previous?: RTCInboundRtpStreamStats;
  private stalled = 0;

  sample(report: RTCStatsReport) {
    let inbound: RTCInboundRtpStreamStats | undefined;
    let selected: string | undefined;
    report.forEach((entry) => {
      if (entry.type === 'inbound-rtp' && entry.kind === 'video') inbound = entry;
      if (entry.type === 'transport') selected = entry.selectedCandidatePairId;
    });
    const details: string[] = [];
    const pair = selected && report.get(selected);
    if (typeof pair?.currentRoundTripTime === 'number') {
      details.push(`${Math.round(pair.currentRoundTripTime * 1000)} ms RTT`);
    }

    const prev = this.previous;
    this.previous = inbound;
    if (inbound && prev && inbound.id === prev.id && inbound.timestamp > prev.timestamp &&
        inbound.bytesReceived !== undefined && prev.bytesReceived !== undefined &&
        inbound.packetsReceived !== undefined && prev.packetsReceived !== undefined &&
        inbound.bytesReceived >= prev.bytesReceived && inbound.packetsReceived >= prev.packetsReceived) {
      const elapsed = inbound.timestamp - prev.timestamp;
      const bytes = inbound.bytesReceived - prev.bytesReceived;
      details.push(`${Math.round(bytes * 8 / elapsed)} kbps received`);
      const received = inbound.packetsReceived - prev.packetsReceived;
      // Late packets can lower the cumulative lost count.
      if (inbound.packetsLost !== undefined && prev.packetsLost !== undefined) {
        const lost = Math.max(0, inbound.packetsLost - prev.packetsLost);
        if (received + lost > 0) details.push(`${(100 * lost / (received + lost)).toFixed(1)}% loss`);
      }
      if (received && typeof inbound.jitter === 'number') {
        details.push(`${Math.round(inbound.jitter * 1000)} ms jitter`);
      }
      // A still phone is healthy. Fail over only after three consecutive
      // busy samples with no decoder progress.
      if (received >= 10 && typeof inbound.framesDecoded === 'number' && inbound.framesDecoded === prev.framesDecoded) {
        this.stalled++;
      } else {
        this.stalled = 0;
      }
    } else {
      this.stalled = 0;
    }
    return { details: details.join(' · '), stalled: this.stalled >= 3 };
  }
}

// The existing view-authorized WebSocket carries one offer and answer and
// owns the lifetime of the peer. The phone's audio and control stay separate.
export class RTCVideo {
  private socket: WebSocket;
  private peer: RTCPeerConnection;
  private video: HTMLVideoElement;
  private timeout: ReturnType<typeof setTimeout>;
  private frame: number | null = null;
  private closed = false;
  private statsTimer?: ReturnType<typeof setTimeout>;
  private metrics = new RTCMetrics();
  private bitrate = 0;
  private details = '';

  constructor(
    url: string,
    private render: (video: HTMLVideoElement, now: number, bitrate: number) => void,
    private ended: (restart: boolean) => void,
    private onStats: (details: string, bitrate: number) => void,
  ) {
    const peer = this.peer = new RTCPeerConnection({ iceServers: [] });
    const video = this.video = document.createElement('video');
    video.muted = true;
    video.playsInline = true;
    const socket = this.socket = new WebSocket(url);
    // Covers blocked UDP, incompatible codecs and a peer that connects
    // but never produces a picture. Still screens need no ongoing timer.
    this.timeout = setTimeout(() => this.fail(), 4000);
    socket.onclose = (event) => this.fail(event?.code === 1012);
    socket.onmessage = (event) => {
      if (this.closed) return;
      void this.answer(event.data).catch(() => this.fail());
    };
    peer.onconnectionstatechange = () => {
      if (this.closed) return;
      if (peer.connectionState === 'failed') this.fail();
      if (peer.connectionState === 'disconnected') {
        clearTimeout(this.timeout);
        this.timeout = setTimeout(() => this.fail(), 2000);
      }
      if (peer.connectionState === 'connected' && video.videoWidth) clearTimeout(this.timeout);
    };
  }

  private async answer(data: string) {
    const offer = JSON.parse(data);
    const { peer, video, socket } = this;
    if (offer.type !== 'offer') throw new Error('Missing RTC offer');
    this.bitrate = offer.bitrate;
    // Further messages report accepted targets on this same peer. An
    // update can arrive during negotiation or while the screen is still.
    socket.onmessage = ({ data }) => {
      if (this.closed) return;
      let message;
      try { message = JSON.parse(data); } catch { return; }
      if (message?.type !== 'bitrate' || !Number.isSafeInteger(message.bitrate) || message.bitrate <= 0) return;
      this.bitrate = message.bitrate;
      this.onStats(this.details, this.bitrate);
    };
    peer.ontrack = ({ track, receiver }) => {
      if (this.closed) return;
      if ('jitterBufferTarget' in receiver) receiver.jitterBufferTarget = 0;
      track.onended = () => this.fail();
      video.srcObject = new MediaStream([track]);
      const draw = (now: number) => {
        if (this.closed) return;
        if (peer.connectionState !== 'disconnected') clearTimeout(this.timeout);
        this.render(video, now, this.bitrate);
        this.frame = video.requestVideoFrameCallback(draw);
      };
      this.frame = video.requestVideoFrameCallback((now) => {
        if (this.closed) return;
        void this.pollStats();
        draw(now);
      });
      void video.play().catch(() => this.fail());
    };
    await peer.setRemoteDescription(offer);
    const answer = await peer.createAnswer();
    await peer.setLocalDescription(answer);
    // Send the original SDP, before the browser appends local candidates.
    // The browser initiates ICE checks toward the server's published port.
    if (!this.closed) socket.send(JSON.stringify(answer));
  }

  private async pollStats() {
    try {
      if (document.hidden) {
        this.metrics = new RTCMetrics();
        return;
      }
      const report = await this.peer.getStats();
      if (this.closed) return;
      const { details, stalled } = this.metrics.sample(report);
      if (stalled) this.fail();
      else {
        this.details = details;
        this.onStats(details, this.bitrate);
      }
    } catch {
      // Missing stats should never interrupt working video.
    } finally {
      if (!this.closed) this.statsTimer = setTimeout(() => void this.pollStats(), 2000);
    }
  }

  private fail(restart = false) {
    if (this.closed) return;
    this.close();
    this.ended(restart);
  }

  close() {
    this.closed = true;
    clearTimeout(this.statsTimer);
    clearTimeout(this.timeout);
    if (this.frame !== null) this.video.cancelVideoFrameCallback(this.frame);
    this.video.pause();
    this.video.srcObject = null;
    this.peer.close();
    this.socket.close();
  }
}
