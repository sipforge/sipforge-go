package event

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func TestPublicationDraftSnapshotsHeaderAndExpiryPreferences(t *testing.T) {
	client := newTestPublicationRequestClient(t, PublicationOptions{
		Expires: 90, HasExpires: true, Headers: []sip.Header{testPublicationField(t, "X-Publication", "earlier")},
	})
	first := prepareTestPublication(t, client, PublicationInitial)
	firstValue := []byte("first")
	secondValue := []byte("second")
	firstHeader, err := sip.BorrowGenericHeader([]byte("X-Publication"), firstValue)
	if err != nil {
		t.Fatal(err)
	}
	secondHeader, err := sip.BorrowGenericHeader([]byte("X-Publication"), secondValue)
	if err != nil {
		t.Fatal(err)
	}
	headers := []sip.Header{firstHeader, secondHeader}
	if err := client.SetHeaders(headers); err != nil {
		t.Fatal(err)
	}
	clear(headers)
	clear(firstValue)
	clear(secondValue)
	for _, name := range []string{"o", "SIP-If-Match", "l"} {
		if err := client.SetHeaders([]sip.Header{testPublicationField(t, name, "override")}); !errors.Is(err, ErrInvalidPublication) {
			t.Fatalf("SetHeaders accepted managed %s: %v", name, err)
		}
	}
	if err := client.SetExpires(math.MaxUint32, true); err != nil {
		t.Fatal(err)
	}
	if err := client.SetExpires(0, true); !errors.Is(err, ErrInvalidPublication) {
		t.Fatalf("zero expiry preference error = %v", err)
	}
	if err := first.Message().AppendHeader(testPublicationField(t, "X-Publication", "draft only")); err != nil {
		t.Fatal(err)
	}
	refresh := prepareTestPublication(t, client, PublicationRefresh)
	requirePreparedPublishValues(t, first, "X-Publication", "earlier", "draft only")
	requirePreparedPublishValues(t, first, "Expires", "90")
	requirePreparedPublishValues(t, refresh, "X-Publication", "first", "second")
	requirePreparedPublishValues(t, refresh, "Expires", "4294967295")
	requirePreparedPublishValues(t, refresh, "SIP-If-Match")
	if err := client.SetExpires(37, false); err != nil {
		t.Fatal(err)
	}
	if err := client.SetHeaders(nil); err != nil {
		t.Fatal(err)
	}
	modification := prepareTestPublication(t, client, PublicationModify)
	removal := prepareTestPublication(t, client, PublicationRemove)
	requirePreparedPublishValues(t, modification, "Expires")
	requirePreparedPublishValues(t, modification, "X-Publication")
	requirePreparedPublishValues(t, removal, "Expires", "0")
	requirePreparedPublishValues(t, removal, "SIP-If-Match")
}

func TestPublicationDraftRetainsReferenceAndOriginalIdentity(t *testing.T) {
	client := newTestPublicationRequestClient(t, PublicationOptions{Expires: 13, HasExpires: true})
	request := prepareTestPublication(t, client, PublicationModify)
	retained := request.Retain()
	if retained == nil || retained.out == request.out || retained.Message() != request.Message() {
		t.Fatal("retention must acquire a separate reference to the same draft")
	}
	t.Cleanup(retained.Release)
	message := request.Message()
	index, callID, _ := message.FindHeaderByType(sip.HeaderCallID, 0)
	if err := message.ReplaceHeader(index, testPublicationField(t, "Call-ID", "edited@example.test")); err != nil {
		t.Fatal(err)
	}
	request.Release()
	if request.Message() != nil || request.Retain() != nil || retained.Message() != message {
		t.Fatal("releasing the first reference affected the retained publication draft")
	}
	if retained.callID != string(callID.Value()) || retained.callID == "edited@example.test" ||
		retained.from.Type() != sip.HeaderFrom || retained.to.Type() != sip.HeaderTo ||
		retained.client != client || retained.operation != PublicationModify || !retained.hasExpires || retained.expires != 13 {
		t.Fatal("retained publication metadata changed after editing the shared message")
	}
}

func newTestPublicationRequestClient(t *testing.T, options PublicationOptions) *PublicationClient {
	t.Helper()
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := endpoint.Close(); err != nil {
			t.Error(err)
		}
	})
	options.Event = []byte("publish-test")
	options.TargetText = []byte("sip:resource@example.test")
	options.FromText = []byte("<sip:publisher@example.test>")
	options.ToText = []byte("<sip:recipient@example.test>")
	client, err := NewPublicationClient(endpoint, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

func prepareTestPublication(t *testing.T, client *PublicationClient, operation PublicationOperation) *PublicationRequest {
	t.Helper()
	request, err := client.PreparePublish(operation)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(request.Release)
	return request
}

func testPublicationField(t *testing.T, name, value string) sip.Header {
	t.Helper()
	row, err := sip.NewGenericHeader([]byte(name), []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func requirePreparedPublishValues(t *testing.T, request *PublicationRequest, name string, want ...string) {
	t.Helper()
	var got []string
	for index := 0; ; {
		found, row, ok := request.Message().FindHeaderByName([]byte(name), nil, index)
		if !ok {
			break
		}
		got = append(got, string(row.Value()))
		index = found + 1
	}
	if !slices.Equal(got, want) {
		t.Fatalf("prepared PUBLISH %s = %q, want %q", name, got, want)
	}
}
