package websocket_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/endpoint"
)

type localWirePeer struct {
	socket net.Conn
	reader *bufio.Reader
}

func dialWire(t *testing.T, address netip.AddrPort) localWirePeer {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	return localWirePeer{socket: conn, reader: bufio.NewReader(conn)}
}

func (p localWirePeer) upgrade(t *testing.T, path, headers string) *http.Response {
	t.Helper()
	if _, err := fmt.Fprintf(p.socket, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n%s\r\n",
		path, p.socket.RemoteAddr(), headers); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(p.reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func requireUpgrade(t *testing.T, response *http.Response) {
	t.Helper()
	if response.StatusCode != http.StatusSwitchingProtocols || response.Header.Get("Sec-WebSocket-Protocol") != "sip" ||
		response.Header.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("unexpected SIP WebSocket upgrade: %s, headers %v", response.Status, response.Header)
	}
}

const (
	wsContinued = 0x00
	wsText      = 0x01
	wsBinary    = 0x02
	wsClose     = 0x08
	wsPing      = 0x09
	wsPong      = 0x0a
	wsFinal     = 0x80
)

func (p localWirePeer) writeFrame(t *testing.T, opcode byte, payload []byte) {
	t.Helper()
	if len(payload) > 65535 {
		t.Fatal("wire fixture supports only lengths representable in 16 bits")
	}
	header := []byte{opcode}
	if len(payload) <= 125 {
		header = append(header, 0x80|byte(len(payload)))
	} else {
		header = binary.BigEndian.AppendUint16(append(header, 0x80|126), uint16(len(payload)))
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	frame := append(header, mask[:]...)
	for i, b := range payload {
		frame = append(frame, b^mask[i%len(mask)])
	}
	if n, err := p.socket.Write(frame); err != nil || n != len(frame) {
		t.Fatalf("write WebSocket fixture frame = %d, %v", n, err)
	}
}

func (p localWirePeer) requireControl(t *testing.T, opcode byte, payload []byte) {
	t.Helper()
	var header [2]byte
	if _, err := io.ReadFull(p.reader, header[:]); err != nil {
		t.Fatalf("read WebSocket control frame: %v", err)
	}
	if header[0] != wsFinal|opcode || header[1] > 125 {
		t.Fatalf("invalid server control frame header: %x", header)
	}
	data := make([]byte, int(header[1]))
	if _, err := io.ReadFull(p.reader, data); err != nil {
		t.Fatalf("read control payload: %v", err)
	}
	if payload != nil && !bytes.Equal(data, payload) {
		t.Fatalf("control payload = %x, want %x", data, payload)
	}
}

func wireRequest(callID, contentLength string, body []byte) []byte {
	return fmt.Appendf(nil, "OPTIONS sip:service@example.test SIP/2.0\r\n"+
		"Via: SIP/2.0/WS browser.invalid;branch=z9hG4bK-%s\r\n"+
		"From: <sip:browser@browser.invalid>;tag=client\r\n"+
		"To: <sip:service@example.test>\r\n"+
		"Call-ID: %s\r\n"+
		"CSeq: 1 OPTIONS\r\n"+
		"Max-Forwards: 70\r\n"+
		"Content-Type: application/octet-stream\r\n%s\r\n%s", callID, callID, contentLength, body)
}

func TestWebSocketServerSubprotocolAndOrigin(t *testing.T) {
	server := newEndpoint(t, sipforge.Config{})
	listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{Path: "/ws"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name       string
		path       string
		headers    string
		negotiated bool
	}{
		{"exact token", "/ws", "Sec-WebSocket-Protocol: sip\r\n", true},
		{"exact token after case variant", "/ws", "Sec-WebSocket-Protocol: SIP, sip\r\n", true},
		{"same origin", "/ws", "Sec-WebSocket-Protocol: sip\r\nOrigin: http://" + listener.LocalAddr().String() + "\r\n", true},
		{"no protocol", "/ws", "", false},
		{"wrong case", "/ws", "Sec-WebSocket-Protocol: SIP\r\n", false},
		{"wrong path", "/", "Sec-WebSocket-Protocol: sip\r\n", false},
		{"other origin", "/ws", "Sec-WebSocket-Protocol: sip\r\nOrigin: http://untrusted.invalid\r\n", false},
		{"other origin scheme", "/ws", "Sec-WebSocket-Protocol: sip\r\nOrigin: https://" + listener.LocalAddr().String() + "\r\n", false},
		{"null origin", "/ws", "Sec-WebSocket-Protocol: sip\r\nOrigin: null\r\n", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			peer := dialWire(t, listener.LocalAddr())
			resp := peer.upgrade(t, tt.path, tt.headers)
			if tt.negotiated {
				requireUpgrade(t, resp)
				return
			}
			if resp.StatusCode < 400 || resp.StatusCode >= 500 {
				t.Fatalf("upgrade response = %q, want a client error", resp.Status)
			}
		})
	}
}

func TestWebSocketMessageBoundaryAndFragmentedControl(t *testing.T) {
	server := newEndpoint(t, sipforge.Config{})
	listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan []byte, 4)
	register(t, server, sipforge.Module{Name: "wire", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
		return publish(t, events, bytes.Clone(in.FrameBytes()))
	}})
	peer := dialWire(t, listener.LocalAddr())
	requireUpgrade(t, peer.upgrade(t, "/", "Sec-WebSocket-Protocol: sip\r\n"))

	invalid := wireRequest("invalid", "Content-Length: 0\r\n", []byte("extra"))
	text := wireRequest("fragmented", "", []byte("café"))
	binary := wireRequest("binary", "l: 3\r\n", []byte{0xff, 0x80, 0})

	peer.writeFrame(t, wsFinal|wsText, invalid)
	// Fragment inside a UTF-8 character. Validation applies to the message.
	peer.writeFrame(t, wsText, text[:len(text)-1])
	peer.writeFrame(t, wsFinal|wsPing, []byte("between"))
	peer.requireControl(t, wsPong, []byte("between"))
	select {
	case got := <-events:
		t.Fatalf("partial or length-mismatched SIP message reached dispatch: %q", got)
	default:
	}
	peer.writeFrame(t, wsFinal|wsContinued, text[len(text)-1:])
	peer.writeFrame(t, wsFinal|wsBinary, binary)
	for _, want := range [][]byte{text, binary} {
		if got := await(t, events, "SIP frame"); !bytes.Equal(got, want) {
			t.Fatalf("received %q, want exact SIP message %q", got, want)
		}
	}
}

func TestWebSocketControlProgressWhileSIPCallbackIsBlocked(t *testing.T) {
	for _, control := range []struct {
		name, payload string
		opcode        byte
		answer        byte
	}{
		{"ping", "still-reading", wsPing, wsPong},
		{"close", "\x03\xe8", wsClose, wsClose},
	} {
		t.Run(control.name, func(t *testing.T) {
			server := newEndpoint(t, sipforge.Config{})
			listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{})
			if err != nil {
				t.Fatal(err)
			}
			entered := make(chan string, 4)
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			t.Cleanup(unblock)
			first := wireRequest("first", "Content-Length: 0\r\n", nil)
			second := wireRequest("second", "Content-Length: 0\r\n", nil)
			register(t, server, sipforge.Module{Name: "blocked-wire", ReceiveRequest: func(in *sipforge.ReceiveContext) bool {
				which := "second"
				if bytes.Equal(in.FrameBytes(), first) {
					which = "first"
				} else if !bytes.Equal(in.FrameBytes(), second) {
					t.Errorf("unexpected packet %q", in.FrameBytes())
				}
				publish(t, entered, which)
				if which == "first" {
					<-release
				}
				return true
			}})
			peer := dialWire(t, listener.LocalAddr())
			requireUpgrade(t, peer.upgrade(t, "/", "Sec-WebSocket-Protocol: sip\r\n"))
			peer.writeFrame(t, wsFinal|wsText, first)
			if got := await(t, entered, "first SIP callback to enter"); got != "first" {
				t.Fatalf("first callback saw %q", got)
			}
			peer.writeFrame(t, wsFinal|wsText, second)
			peer.writeFrame(t, wsFinal|control.opcode, []byte(control.payload))
			var want []byte
			if control.answer == wsPong {
				want = []byte(control.payload)
			}
			peer.requireControl(t, control.answer, want)
			select {
			case got := <-entered:
				t.Fatalf("dispatched %q before first hook completed", got)
			default:
			}
			unblock()
			if got := await(t, entered, "second SIP callback"); got != "second" {
				t.Fatalf("second callback saw %q", got)
			}
		})
	}
}

func TestWebSocketAssemblyDeadlineIsIndependentOfIdleDeadline(t *testing.T) {
	server := newEndpoint(t, sipforge.Config{})
	listener, err := server.StartWS(loopback, endpoint.WSListenerOptions{TCPListenerOptions: sipforge.TCPListenerOptions{
		FrameTimeout: 150 * time.Millisecond, InitialIdleTimeout: 4 * time.Second,
	}})
	if err != nil {
		t.Fatal(err)
	}
	register(t, server, sipforge.Module{Name: "incomplete-wire", ReceiveRequest: func(*sipforge.ReceiveContext) bool {
		t.Error("incomplete SIP data reached dispatch")
		return true
	}})
	for _, tt := range []struct {
		name  string
		write func(*testing.T, localWirePeer)
	}{
		{"split frame header", func(t *testing.T, peer localWirePeer) {
			t.Helper()
			if _, err := peer.socket.Write([]byte{wsFinal | wsText}); err != nil {
				t.Fatal(err)
			}
		}},
		{"unfinished fragmented message", func(t *testing.T, peer localWirePeer) {
			t.Helper()
			peer.writeFrame(t, wsText, []byte("OPTIONS "))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			peer := dialWire(t, listener.LocalAddr())
			requireUpgrade(t, peer.upgrade(t, "/", "Sec-WebSocket-Protocol: sip\r\n"))
			tt.write(t, peer)
			if err := peer.socket.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			frame, err := peer.reader.ReadByte()
			if err == nil && frame != wsFinal|wsClose {
				t.Fatalf("unexpected server frame byte 0x%02x", frame)
			}
			if failure, ok := errors.AsType[net.Error](err); ok && failure.Timeout() {
				t.Fatalf("connection survived past the frame deadline without a close: %v", err)
			}
		})
	}
}
