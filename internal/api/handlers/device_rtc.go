package handlers

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/XpertaDK/batter/internal/device"
	"github.com/google/uuid"
	ws "github.com/gorilla/websocket"
	"github.com/pion/ice/v4"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

// RTCServer multiplexes all ICE-lite connections on one published UDP port.
// Browsers initiate connectivity checks over the LAN or VPN. No STUN/TURN
// service or browser address list is required.
type RTCServer struct {
	mux ice.UDPMux
	ip  string
}

func ListenRTC(port int, ip string) (*RTCServer, error) {
	if port == 0 {
		return nil, nil
	}
	if ip != "" && net.ParseIP(ip).To4() == nil {
		return nil, fmt.Errorf("BATTER_RTC_IP must be an IPv4 address")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		return nil, err
	}
	return &RTCServer{mux: webrtc.NewICEUDPMux(nil, conn), ip: ip}, nil
}

func (r *RTCServer) Close() error { return r.mux.Close() }

var videoCodec = webrtc.RTPCodecCapability{
	MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
	SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	RTCPFeedback: []webrtc.RTCPFeedback{{Type: "ccm", Parameter: "fir"}}, // Pion adds NACK and PLI
}

func (r *RTCServer) peer(host string) (*webrtc.PeerConnection, error) {
	var settings webrtc.SettingEngine
	settings.SetICEUDPMux(r.mux)
	settings.SetLite(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	ip := r.ip
	if ip == "" {
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if addr := net.ParseIP(host).To4(); addr != nil {
			ip = addr.String()
		}
	}
	if ip != "" {
		if err := settings.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			External: []string{ip}, AsCandidateType: webrtc.ICECandidateTypeHost,
			Mode: webrtc.ICEAddressRewriteReplace,
		}); err != nil {
			return nil, err
		}
	}
	// Only negotiate the codec we actually forward from Android.
	var media webrtc.MediaEngine
	if err := media.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: videoCodec, PayloadType: 102}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(&media))
	return api.NewPeerConnection(webrtc.Configuration{})
}

func (h *DeviceWSHandler) serveRTC(conn *ws.Conn, session *device.Session, host string) error {
	pc, err := h.RTC.peer(host)
	if err != nil {
		return err
	}
	defer pc.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{}, 1)
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			select {
			case ready <- struct{}{}:
			default:
			}
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			cancel()
		}
	})
	track, err := webrtc.NewTrackLocalStaticRTP(videoCodec, "screen", "batter")
	if err != nil {
		return err
	}
	transceiver, err := pc.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		return err
	}
	rate, changed := session.VideoRate()
	if err := h.signalRTC(conn, pc, rate); err != nil {
		return err
	}
	conn.SetReadLimit(maxVideoClientMessage)
	h.keepAlive(conn, ctx.Done())
	go func() {
		defer cancel()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	select {
	case <-ready:
	case <-ctx.Done():
		return nil
	case <-session.Done():
		return nil
	case <-time.After(8 * time.Second):
		return errors.New("ICE connection timed out")
	}

	// Subscribe only once DTLS is ready so the first keyframe isn't lost.
	id := uuid.NewString()
	frames := session.SubscribeVideo(id)
	defer session.UnsubscribeVideo(id)
	defer func() {
		// A session change should retry WebRTC, not permanently switch to TCP.
		if !session.IsAlive() || h.deviceManager.GetSession(session.Serial) != session {
			_ = conn.WriteControl(ws.CloseMessage, ws.FormatCloseMessage(ws.CloseServiceRestart, "session changed"), time.Now().Add(time.Second))
		}
	}()
	video := newVideoRTP(session.GetConfigPacket())
	go h.readFeedback(ctx, transceiver.Sender(), session)
	if err := session.RequestKeyframe(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-session.Done():
			return nil
		case <-changed:
			rate, changed = session.VideoRate()
			data, err := json.Marshal(struct {
				Type    string `json:"type"`
				BitRate int    `json:"bitrate"`
			}{"bitrate", rate})
			if err != nil {
				return err
			}
			if err := h.write(conn, ws.TextMessage, data); err != nil {
				return err
			}
		case msg, ok := <-frames:
			if !ok {
				return nil
			}
			for _, packet := range video.packets(msg) {
				if err := track.WriteRTP(packet); err != nil {
					return err
				}
			}
		}
	}
}

func (h *DeviceWSHandler) signalRTC(conn *ws.Conn, pc *webrtc.PeerConnection, bitrate int) error {
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		return err
	}
	select {
	case <-gathered:
	case <-time.After(3 * time.Second):
		return errors.New("ICE gathering timed out")
	}
	data, err := json.Marshal(struct {
		*webrtc.SessionDescription
		BitRate int `json:"bitrate"`
	}{pc.LocalDescription(), bitrate})
	if err != nil {
		return err
	}
	if err := h.write(conn, ws.TextMessage, data); err != nil {
		return err
	}
	conn.SetReadLimit(64 << 10)
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	var answer webrtc.SessionDescription
	if err := conn.ReadJSON(&answer); err != nil {
		return err
	}
	if answer.Type != webrtc.SDPTypeAnswer || strings.Contains(answer.SDP, "a=candidate:") {
		return errors.New("expected candidate-free ICE-lite answer")
	}
	return pc.SetRemoteDescription(answer)
}

// Leave headroom for RTP extensions, SRTP, UDP and the VPN encapsulation.
const videoRTPMTU = 1100

type videoRTP struct {
	packer  rtp.Packetizer
	config  []byte
	lastPTS uint64
	started bool
}

func newVideoRTP(config []byte) *videoRTP {
	return &videoRTP{
		packer: rtp.NewPacketizer(videoRTPMTU, 102, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000),
		config: config,
	}
}

func (v *videoRTP) packets(msg []byte) []*rtp.Packet {
	flags := binary.BigEndian.Uint64(msg)
	if flags&device.PacketFlagConfig != 0 {
		v.config = msg
		return nil
	}
	pts := flags & device.PacketPTSMask
	if v.started {
		// Advance before packetizing: screen frames arrive at variable
		// intervals. Encoder resets can also restart the timestamp clock.
		step := uint32(3000)
		if pts > v.lastPTS {
			step = max(1, uint32((pts-v.lastPTS)*9/100))
		}
		v.packer.SkipSamples(step)
	}
	v.started, v.lastPTS = true, pts
	payload := msg[12:]
	if flags&device.PacketFlagKeyFrame != 0 && len(v.config) > 12 {
		payload = append(v.config[12:len(v.config):len(v.config)], payload...)
	}
	return v.packer.Packetize(payload, 0)
}

// Avoid oscillation. Require sustained loss and a much longer
// healthy period before probing upward. Idle reports are not bandwidth data.
type linkHealth struct {
	since     time.Time
	lastSeq   uint32
	bad, good int
}

func (l *linkHealth) observe(now time.Time, r rtcp.ReceptionReport) (change, down bool) {
	seq := r.LastSequenceNumber
	delta := seq - l.lastSeq
	l.lastSeq = seq
	if l.since.IsZero() {
		l.since = now
		return false, false
	}
	if delta < 10 || delta > 1<<31 {
		l.bad, l.good = 0, 0
		return false, false
	}
	switch {
	case r.FractionLost >= 10: // about 4 percent
		l.bad++
		l.good = 0
	case r.FractionLost <= 1 && r.Jitter < 2700: // below 30 ms at 90 kHz
		l.good++
		l.bad = 0
	default:
		l.bad, l.good = 0, 0
	}
	elapsed := now.Sub(l.since)
	down = l.bad >= 3 && elapsed >= 3*time.Second
	if down || (l.good >= 12 && elapsed >= 15*time.Second) {
		l.since, l.bad, l.good = now, 0, 0
		return true, down
	}
	return false, false
}

func (h *DeviceWSHandler) readFeedback(ctx context.Context, sender *webrtc.RTPSender, session *device.Session) {
	var health linkHealth
	for {
		packets, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, packet := range packets {
			switch p := packet.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				_ = session.RequestRecoveryFrame()
			case *rtcp.ReceiverReport:
				for _, r := range p.Reports {
					if change, down := health.observe(time.Now(), r); change {
						if err := h.deviceManager.AdaptVideoRate(ctx, session, down); err != nil {
							h.logger.Warn("video rate change failed", "serial", session.Serial, "error", err)
						}
					}
				}
			}
		}
	}
}
