package handlers

import (
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/XpertaDK/batter/internal/device"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

func testRTC(t *testing.T) *RTCServer {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	r := &RTCServer{mux: webrtc.NewICEUDPMux(nil, c)}
	t.Cleanup(func() { r.Close() })
	return r
}

func TestWebRTCLoopback(t *testing.T) {
	rtc := testRTC(t)
	session, base := fakePhoneSession(t, func(h *DeviceWSHandler) { h.RTC = rtc })
	conn := dial(t, base+"video?rtc=1")
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var offer webrtc.SessionDescription
	if err := conn.ReadJSON(&offer); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(offer.SDP, "a=ice-lite") || !strings.Contains(offer.SDP, "127.0.0.1 ") || !strings.Contains(offer.SDP, "a=sendonly") {
		t.Fatal(offer.SDP)
	}

	var settings webrtc.SettingEngine
	settings.SetIncludeLoopbackCandidate(true)
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	got := make(chan bool, 1)
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		p, _, err := track.ReadRTP()
		got <- err == nil && track.Codec().MimeType == webrtc.MimeTypeH264 && len(p.Payload) > 0
	})
	if err := pc.SetRemoteDescription(offer); err != nil {
		t.Fatal(err)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteJSON(answer); err != nil {
		t.Fatal(err)
	}
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("missing H264 RTP payload")
		}
	case <-time.After(6 * time.Second):
		t.Fatalf("no video: state %v, offer %s", pc.ConnectionState(), offer.SDP)
	}
	conn.Close()
	waitSubscribers(t, session, 0, time.Second)
}

func TestVideoRTPPacketization(t *testing.T) {
	frame := func(flags uint64, payload []byte) []byte {
		return append(binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint64(nil, flags), uint32(len(payload))), payload...)
	}
	v := newVideoRTP(nil)
	config := []byte{0, 0, 0, 1, 0x67, 1, 2, 3, 0, 0, 1, 0x68, 4}
	if len(v.packets(frame(device.PacketFlagConfig, config))) != 0 {
		t.Fatal("standalone config packet")
	}
	key := append([]byte{0, 0, 1, 0x65}, make([]byte, 3500)...)
	packets := v.packets(frame(device.PacketFlagKeyFrame|1000, key))
	if len(packets) != 5 || packets[0].Payload[0]&31 != 24 {
		t.Fatal("expected STAP-A and fragmented IDR")
	}
	for i, p := range packets {
		if p.MarshalSize() > videoRTPMTU || p.Marker != (i == len(packets)-1) || p.Timestamp != packets[0].Timestamp {
			t.Fatalf("bad fragment %d: %+v", i, p.Header)
		}
	}
	delta := v.packets(frame(51000, []byte{0, 0, 1, 0x41, 1}))
	if delta[0].Timestamp-packets[0].Timestamp != 4500 {
		t.Fatal("lost variable frame timing")
	}
}

func TestLinkHealth(t *testing.T) {
	var link linkHealth
	now := time.Now()
	var seq uint32
	report := func(loss uint8, packets uint32) (bool, bool) {
		now = now.Add(time.Second)
		seq += packets
		return link.observe(now, rtcp.ReceptionReport{FractionLost: loss, LastSequenceNumber: seq})
	}
	for i := 0; i < 3; i++ {
		if change, _ := report(16, 100); change {
			t.Fatal("early downshift")
		}
	}
	if change, down := report(16, 100); !change || !down {
		t.Fatal("sustained loss ignored")
	}
	for i := 0; i < 50; i++ {
		if change, _ := report(0, 0); change {
			t.Fatal("idle is not recovery")
		}
	}
	for i := 0; i < 11; i++ {
		if change, _ := report(0, 100); change {
			t.Fatal("early recovery")
		}
	}
	if change, down := report(0, 100); !change || down {
		t.Fatal("healthy recovery ignored")
	}
}
