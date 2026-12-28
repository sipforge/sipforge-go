package recording_test

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/invite"
	"github.com/sipforge/sipforge-go/recording"
	"github.com/sipforge/sipforge-go/sip"
)

func TestRecordingMetadataGuardSurvivesNativeInitialRetry(t *testing.T) {
	for _, status := range []int{302, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			e, native := recEndpoint(t, sipforge.LoggingConfig{})
			local := recUDP(t, e)
			peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = peer.Close() })
			peerAddress := peer.LocalAddr().(*net.UDPAddr).AddrPort()
			service, err := recording.Register(native, recording.VerifyOptions{})
			if err != nil {
				t.Fatal(err)
			}
			options := invite.SessionOptions{}
			fields := fmt.Sprintf("Contact: <sip:alternate@%s>\r\n", peerAddress)
			if status == 302 {
				options.OnRedirect = func(*invite.Session, invite.RedirectEvent) invite.RedirectAction { return invite.RedirectFollow }
			} else {
				if err := native.EnableSessionTimers(); err != nil {
					t.Fatal(err)
				}
				options.SessionTimer = invite.SessionTimerOptions{Policy: invite.SessionTimerSupported, Interval: 100 * time.Second}
				fields = "Min-SE: 120\r\n"
			}
			offer := recDescription(t, recSDPHead)
			hook := make(chan error, 1)
			var invites atomic.Int32
			_, err = e.RegisterModule(sipforge.Module{
				Name: "test-recording-retry-mime-edit",
				TransmitRequest: func(out *sipforge.SendContext) error {
					if out.Message().Method().Kind() != sip.MethodInvite || invites.Add(1) != 2 {
						return nil
					}
					err := recording.SetBody(out.Message(), offer, []byte("<changed/>"))
					hook <- err
					return err
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			s, err := service.NewClient(recording.SRC, sipforge.ClientDialogOptions{
				LocalText:   []byte(fmt.Sprintf("<sip:sender@%s>", local.LocalAddr())),
				RemoteText:  []byte(fmt.Sprintf("<sip:recorder@%s>", peerAddress)),
				ContactText: []byte(fmt.Sprintf("<sip:sender@%s>", local.LocalAddr())),
			}, options)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Release()
			out, err := s.PrepareInvite(offer, []byte("<original/>"))
			if err != nil {
				t.Fatal(err)
			}
			result, pending, err := s.SendInvite(t.Context(), out, local, peerAddress, invite.ClientSendOptions{})
			if err != nil {
				out.Release()
			}
			if err != nil || pending || result.Err != nil {
				t.Fatalf("first recording INVITE = %+v, %t, %v", result, pending, err)
			}

			original, source := readRecordingRetryDatagram(t, peer)
			if !recording.RecognizeInvitation(original, recording.SRC) {
				t.Fatal("original recording role missing")
			}
			if metadata, present, err := recording.FindMetadata(original, false); err != nil || !present || string(metadata) != "<original/>" {
				t.Fatalf("original metadata = %q, present %t, %v", metadata, present, err)
			}
			field := func(kind sip.HeaderType) []byte {
				_, row, found := original.FindHeaderByType(kind, 0)
				if !found {
					t.Fatalf("missing original header %v", kind)
				}
				return row.Value()
			}
			wire := fmt.Sprintf("SIP/2.0 %d %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s;tag=peer\r\nCall-ID: %s\r\nCSeq: %s\r\n%sContent-Length: 0\r\n\r\n",
				status, sip.DefaultReasonPhrase(status), field(sip.HeaderVia), field(sip.HeaderFrom), field(sip.HeaderTo), field(sip.HeaderCallID), field(sip.HeaderCSeq), fields)
			if _, err := peer.WriteToUDP([]byte(wire), source); err != nil {
				t.Fatal(err)
			}
			ack, _ := readRecordingRetryDatagram(t, peer)
			if ack.Method().Kind() != sip.MethodAck {
				t.Fatalf("expected ACK for %d, received %s", status, ack.Method().Token())
			}
			if err := recAwait(t, hook); err != nil {
				t.Fatal(err)
			}
			if err := peer.SetReadDeadline(time.Now().Add(60 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := peer.ReadFromUDP(make([]byte, 8192)); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("changed metadata on retry %d reached the peer, read: %v", status, err)
			}
		})
	}
}

func readRecordingRetryDatagram(t *testing.T, peer *net.UDPConn) (*sip.Message, *net.UDPAddr) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 8192)
	n, source, err := peer.ReadFromUDP(data)
	if err != nil {
		t.Fatal(err)
	}
	message, err := sip.Parse(data[:n])
	if err != nil {
		t.Fatal(err)
	}
	return message, source
}
