package presence_test

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/presence"
	"github.com/sipforge/sipforge-go/sip"
)

func pidfPublicationHeader(t *testing.T, message *sip.Message, field sip.HeaderType) string {
	t.Helper()
	_, header, found := message.FindHeaderByType(field, 0)
	if !found {
		t.Fatalf("PUBLISH packet has no header of type %v", field)
	}
	return string(header.Value())
}

func pidfPublicationValues(message *sip.Message, name string) []string {
	var values []string
	for i := range message.HeaderCount() {
		row, _ := message.HeaderAt(i)
		if strings.EqualFold(string(row.WireName()), name) {
			values = append(values, string(row.Value()))
		}
	}
	return values
}

func TestPIDFFullPublicationReplacementRetainsTupleIdentityAndConditions(t *testing.T) {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	transport, err := endpoint.StartUDP(netip.MustParseAddrPort("127.0.0.1:0"), sipforge.UDPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Release)
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })

	type completion struct {
		client *event.PublicationClient
		result event.PublicationResult
	}
	outcomes := make(chan completion, 8)
	token := &struct{ fixture string }{"pidf-publication"}
	client, err := event.NewPublicationClient(endpoint, event.PublicationOptions{
		Event: []byte("presence"), TargetText: []byte(fmt.Sprintf("sip:alice@%s", peer.LocalAddr())),
		FromText: []byte("<sip:publisher@example.test>"), ToText: []byte("<sip:alice@example.test>"),
		Expires: 90, HasExpires: true, Token: token,
		OnComplete: func(client *event.PublicationClient, result event.PublicationResult) {
			outcomes <- completion{client, result}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)

	for _, stage := range []struct {
		name      string
		operation event.PublicationOperation
		condition string
		newTag    string
		grant     uint32
		entries   []presence.TupleStatus
	}{
		{
			name: "initial A/B", operation: event.PublicationInitial, newTag: "AbC-7.x", grant: 60,
			entries: []presence.TupleStatus{
				{ID: "A", Open: true, Contact: "sip:desk@example.test"},
				{ID: "B", Open: false, Contact: "sip:mobile@example.test"},
			},
		},
		{
			name: "replace with A/C", operation: event.PublicationModify, condition: "AbC-7.x", newTag: "Replace-8.y", grant: 55,
			entries: []presence.TupleStatus{
				{ID: "A", Open: false, Contact: "sip:desk@example.test"},
				{ID: "C", Open: true, Contact: "sip:tablet@example.test"},
			},
		},
		{name: "refresh without content", operation: event.PublicationRefresh, condition: "Replace-8.y", newTag: "Refresh-9.z", grant: 50},
		{name: "remove without content", operation: event.PublicationRemove, condition: "Refresh-9.z", newTag: "Removal-0", grant: 0},
	} {
		if !t.Run(stage.name, func(t *testing.T) {
			draft, err := client.PreparePublish(stage.operation)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if draft.Message() != nil {
					draft.Release()
				}
			}()
			if draft.Message().Body() != nil {
				t.Fatal("prepared PUBLISH unexpectedly has a body")
			}
			if stage.entries != nil {
				body, err := presence.BuildPIDF(pidfTestEntity, stage.entries, presence.PIDFBodyOptions{DisableTimestamps: true})
				if err != nil {
					t.Fatal(err)
				}
				if err := draft.Message().SetBody(body); err != nil {
					t.Fatal(err)
				}
			}
			if err := client.SendPublish(t.Context(), draft, event.PublicationSendOptions{Transport: transport}); err != nil {
				t.Fatal(err)
			}
			if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			buffer := make([]byte, 8192)
			n, from, err := peer.ReadFromUDPAddrPort(buffer)
			if err != nil || from != transport.LocalAddr() {
				t.Fatalf("read loopback PUBLISH from %v: %v", from, err)
			}
			wire, err := sip.Parse(buffer[:n])
			if err != nil || !wire.IsRequest() || string(wire.Method().Token()) != "PUBLISH" {
				t.Fatalf("expected PUBLISH, packet=%q err=%v", buffer[:n], err)
			}
			eventValues := pidfPublicationValues(wire, "Event")
			if len(eventValues) != 1 || eventValues[0] != "presence" {
				t.Fatalf("wire Event field = %q", eventValues)
			}
			if values := pidfPublicationValues(wire, "SIP-If-Match"); stage.condition == "" && len(values) != 0 ||
				stage.condition != "" && (len(values) != 1 || values[0] != stage.condition) {
				t.Fatalf("SIP-If-Match = %q, want %q", values, stage.condition)
			}
			if stage.entries == nil {
				if body := wire.Body(); body != nil && len(body.Bytes()) != 0 {
					t.Fatalf("bodyless operation sent content: %q", body.Bytes())
				}
				if contentType := pidfPublicationValues(wire, "Content-Type"); len(contentType) != 0 {
					t.Fatalf("bodyless publication sent Content-Type %q", contentType)
				}
			} else {
				body := wire.Body()
				if body == nil || pidfPublicationHeader(t, wire, sip.HeaderContentType) != "application/pidf+xml" {
					t.Fatalf("state-bearing PUBLISH did not contain PIDF: %q", buffer[:n])
				}
				presenceWire := decodePIDFWire(t, body.Bytes())
				if pidfWireAttr(presenceWire, "", "entity") != pidfTestEntity || len(presenceWire.Children) != len(stage.entries) {
					t.Fatalf("PUBLISH did not carry the full supplied state: %+v", presenceWire)
				}
				for i, tuple := range presenceWire.Children {
					want := stage.entries[i]
					if tuple.XMLName != pidfName("tuple") || pidfWireAttr(tuple, "", "id") != want.ID {
						t.Fatalf("tuple %d had wrong identity: %+v want=%+v", i, tuple, want)
					}
					requirePIDFChildren(t, tuple, pidfName("status"), pidfName("contact"))
					requirePIDFChildren(t, tuple.Children[0], pidfName("basic"))
					basic := "closed"
					if want.Open {
						basic = "open"
					}
					if tuple.Children[0].Children[0].Text != basic || tuple.Children[1].Text != want.Contact {
						t.Fatalf("tuple %d lost supplied availability or contact: %+v want=%+v", i, tuple, want)
					}
				}
			}
			to := pidfPublicationHeader(t, wire, sip.HeaderTo)
			if strings.Contains(to, ";tag=") {
				t.Fatalf("publication picked up peer's earlier To tag: %q", to)
			}
			response := fmt.Appendf(nil, "SIP/2.0 200 Published\r\nVia: %s\r\nFrom: %s\r\nTo: %s;tag=compositor\r\nCall-ID: %s\r\nCSeq: %s\r\nSIP-ETag: %s\r\nExpires: %d\r\nContent-Length: 0\r\n\r\n",
				pidfPublicationHeader(t, wire, sip.HeaderVia), pidfPublicationHeader(t, wire, sip.HeaderFrom), to,
				pidfPublicationHeader(t, wire, sip.HeaderCallID), pidfPublicationHeader(t, wire, sip.HeaderCSeq),
				stage.newTag, stage.grant)
			if n, err := peer.WriteToUDPAddrPort(response, transport.LocalAddr()); err != nil || n != len(response) {
				t.Fatalf("write compositor response %d/%d: %v", n, len(response), err)
			}
			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case got := <-outcomes:
				result := got.result
				if got.client != client || result.Operation != stage.operation || result.Token != token ||
					result.Err != nil || result.StatusCode != 200 || !result.HasGrant || result.Grant != stage.grant {
					t.Fatalf("PUBLISH completion = %+v want grant=%d", got, stage.grant)
				}
				if stage.grant == 0 && len(result.EntityTag) != 0 ||
					stage.grant > 0 && string(result.EntityTag) != stage.newTag {
					t.Fatalf("PUBLISH completion condition = %q for grant=%d", result.EntityTag, stage.grant)
				}
			case <-timer.C:
				t.Fatal("publication completion timed out")
			}
		}) {
			return
		}
	}
}
