package sipforge_test

import (
	"context"
	"fmt"
	"net/netip"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/endpoint"
	"github.com/sipforge/sipforge-go/sip"
)

func ExampleEndpoint_StartWS() {
	ep, err := sipforge.NewEndpoint(sipforge.Config{})
	if err != nil {
		return
	}
	defer ep.Close()

	listener, err := ep.StartWS(netip.MustParseAddrPort("127.0.0.1:0"), endpoint.WSListenerOptions{Path: "/sip"})
	if err != nil {
		return
	}
	defer listener.Close()
	fmt.Println(listener.LocalAddr())
}

func ExampleEndpoint_AcquireWebSocket() {
	ep, err := sipforge.NewEndpoint(sipforge.Config{})
	if err != nil {
		return
	}
	defer ep.Close()

	conn, err := ep.AcquireWebSocket(context.Background(), "wss://edge.example/sip", endpoint.WebSocketAcquireOptions{})
	if err != nil {
		return
	}
	defer conn.Release()

	method, err := sip.NewMethod([]byte("OPTIONS"))
	if err != nil {
		return
	}
	out, err := ep.NewRequest(endpoint.RequestSpec{
		Method:     method,
		TargetText: []byte("sip:alice@example.org"),
		FromText:   []byte("<sip:caller@example.org>"),
		ToText:     []byte("<sip:alice@example.org>"),
	})
	if err != nil {
		return
	}
	_, _, err = ep.SendRequest(context.Background(), out, endpoint.StatelessOptions{Transport: conn}, nil)
	if err != nil {
		out.Release()
	}
}

func ExampleEndpoint_SendRequest_webSocketRoute() {
	ep, err := sipforge.NewEndpoint(sipforge.Config{
		WebSocket: endpoint.WebSocketClientOptions{Path: "/sip"},
	})
	if err != nil {
		return
	}
	defer ep.Close()

	method, err := sip.NewMethod([]byte("OPTIONS"))
	if err != nil {
		return
	}
	out, err := ep.NewRequest(endpoint.RequestSpec{
		Method:     method,
		TargetText: []byte("sips:alice@edge.example;transport=ws"),
		FromText:   []byte("<sips:caller@example.org>"),
		ToText:     []byte("<sips:alice@edge.example>"),
	})
	if err != nil {
		return
	}
	_, _, err = ep.SendRequest(context.Background(), out, endpoint.StatelessOptions{}, func(_ *sipforge.SendContext, result sipforge.StatelessResult) bool {
		fmt.Println(result.Err)
		return false
	})
	if err != nil {
		out.Release()
	}
}
