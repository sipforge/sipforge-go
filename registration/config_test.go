package registration

import (
	"errors"
	"slices"
	"testing"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/sip"
)

func registrationTestOptions(t *testing.T, target string) Options {
	t.Helper()
	return Options{
		RegistrarText: []byte(target),
		FromText:      []byte("Operator <sip:operator@example.test>"),
		ToText:        []byte("<sip:subscriber@example.test>"),
		Contacts:      registrationTestContacts(t, "<sip:device@192.0.2.10>;expires=30;q=0.7"),
	}
}

func registrationTestContacts(t *testing.T, values ...string) []sip.Header {
	t.Helper()
	rows := make([]sip.Header, 0, len(values))
	for _, value := range values {
		rows = append(rows, preparationHeader(t, "Contact", []byte(value)))
	}
	return rows
}

func registrationTestNew(t *testing.T, e *sipforge.Endpoint, options Options) *Client {
	t.Helper()
	client, err := NewClient(e, options)
	if err != nil || client == nil {
		t.Fatalf("new registration client = %v, %v", client, err)
	}
	t.Cleanup(func() { _ = client.Destroy(true) })
	return client
}

func registrationTestPrepare(t *testing.T, client *Client, mode Mode) *sipforge.SendContext {
	t.Helper()
	out, err := client.PrepareRegister(mode)
	if err != nil || out == nil || out.Message() == nil {
		t.Fatalf("prepare REGISTER mode %d = %v, %v", mode, out, err)
	}
	t.Cleanup(func() {
		if out.Message() != nil {
			out.Release()
		}
	})
	return out
}

func registrationTestURI(t *testing.T, uri *sip.URI) string {
	t.Helper()
	if uri == nil {
		t.Fatal("address has no URI")
	}
	var target [1024]byte
	n, err := uri.WriteToBuffer(target[:], sip.SIPURIWriteOptions{})
	if err != nil {
		t.Fatalf("write URI: %v", err)
	}
	return string(target[:n])
}

func registrationTestAddress(t *testing.T, h sip.Header) *sip.AddressHeader {
	t.Helper()
	address, ok := h.Address()
	if !ok {
		t.Fatalf("invalid address header %s, %q", h.Name(), h.Value())
	}
	return address
}

func registrationTestExpires(t *testing.T, m *sip.Message) Expiry {
	t.Helper()
	_, h, present := m.FindHeaderByType(sip.HeaderExpires, 0)
	if !present {
		return Expiry{}
	}
	expires, ok := h.NumericValue()
	if !ok || expires > uint64(^uint32(0)) {
		t.Fatalf("invalid Expires %q", h.Value())
	}
	return Expiry{Seconds: uint32(expires), Present: true}
}

type registrationTestBinding struct {
	target   string
	expires  Expiry
	wildcard bool
	q        uint16
	qPresent bool
}

func registrationTestBindings(t *testing.T, m *sip.Message) []registrationTestBinding {
	t.Helper()
	var bindings []registrationTestBinding
	for start := 0; ; {
		index, h, found := m.FindHeaderByType(sip.HeaderContact, start)
		if !found {
			return bindings
		}
		a := registrationTestAddress(t, h)
		target := ""
		if !a.Wildcard() {
			target = registrationTestURI(t, a.URI())
		}
		expires, expiresPresent := a.Expires()
		q, qPresent := a.Preference()
		bindings = append(bindings, registrationTestBinding{
			target: target, expires: Expiry{Seconds: expires, Present: expiresPresent},
			wildcard: a.Wildcard(), q: q, qPresent: qPresent,
		})
		start = index + 1
	}
}

func TestRegistrationConfigurationOwnsInputsAndPreparedRequest(t *testing.T) {
	e := newEndpointTest(t, sipforge.Config{EnableTransactions: true})
	t.Cleanup(func() { _ = e.Close() })
	options := registrationTestOptions(t, "sip:registrar.example.test")
	registrarBytes := options.RegistrarText
	uri, err := sip.ParseURI(registrarBytes, sip.URIParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	options.Registrar, options.RegistrarText = uri, nil
	contact := []byte("<sip:device@192.0.2.10>;expires=30;q=0.7")
	options.Contacts = []sip.Header{preparationHeader(t, "Contact", contact)}
	options.Expires = Expiry{Seconds: 120, Present: true}
	client := registrationTestNew(t, e, options)
	clear(registrarBytes)
	clear(options.FromText)
	clear(options.ToText)
	clear(contact)
	clear(options.Contacts)

	a, b := []byte("<sip:route-a.example.test;lr>"), []byte("<sip:route-b.example.test;lr>")
	one, two := []byte("first"), []byte("second")
	if err := client.SetRoutes(preparationHeader(t, "Route", a), preparationHeader(t, "Route", b)); err != nil {
		t.Fatal(err)
	}
	if err := client.AddHeaders(preparationHeader(t, "X-Debug-Route", one)); err != nil {
		t.Fatal(err)
	}
	if err := client.AddHeaders(preparationHeader(t, "X-Debug-Route", two)); err != nil {
		t.Fatal(err)
	}
	clear(a)
	clear(b)
	clear(one)
	clear(two)

	original := registrationTestPrepare(t, client, Update).Message()
	if got, err := original.RequestTargetText(); err != nil || string(got) != "sip:registrar.example.test" {
		t.Fatalf("REGISTER Request-URI = %q, %v", got, err)
	}
	from := registrationTestAddress(t, preparedHeader(t, original, sip.HeaderFrom))
	to := registrationTestAddress(t, preparedHeader(t, original, sip.HeaderTo))
	fromTag, present := from.Tag()
	if len(fromTag) == 0 || !present || registrationTestURI(t, from.URI()) != "sip:operator@example.test" {
		t.Fatalf("REGISTER From = %q", preparedHeader(t, original, sip.HeaderFrom).Value())
	}
	if _, tagged := to.Tag(); tagged || registrationTestURI(t, to.URI()) != "sip:subscriber@example.test" {
		t.Fatalf("REGISTER To = %q", preparedHeader(t, original, sip.HeaderTo).Value())
	}
	cseq := preparedCSeq(t, original)
	if cseq == 0 || original.Method().Kind() != sip.MethodRegister || len(original.Body().Bytes()) != 0 {
		t.Fatalf("unexpected REGISTER start/body: %s %d body %q", original.Method().Token(), cseq, original.Body().Bytes())
	}

	if err := client.SetRoutes(); err != nil {
		t.Fatal(err)
	}
	if err := client.SetContacts(registrationTestContacts(t, "<sip:new@192.0.2.10>")...); err != nil {
		t.Fatal(err)
	}
	if err := client.SetExpiration(Expiry{}); err != nil {
		t.Fatal(err)
	}
	updated := registrationTestPrepare(t, client, Update).Message()
	if preparedCSeq(t, updated) != cseq {
		t.Fatal("preparing REGISTER advanced CSeq")
	}
	beforeID, _ := preparedHeader(t, original, sip.HeaderCallID).CallID()
	afterID, _ := preparedHeader(t, updated, sip.HeaderCallID).CallID()
	updatedTag, _ := registrationTestAddress(t, preparedHeader(t, updated, sip.HeaderFrom)).Tag()
	if len(beforeID) == 0 || string(afterID) != string(beforeID) || string(updatedTag) != string(fromTag) {
		t.Fatalf("prepared identity changed: Call-ID %q to %q, tag %q to %q", beforeID, afterID, fromTag, updatedTag)
	}
	if err := client.Destroy(false); err != nil {
		t.Fatal(err)
	}
	requireForwardValues(t, original, "Route", "<sip:route-a.example.test;lr>", "<sip:route-b.example.test;lr>")
	requireForwardValues(t, updated, "Route")
	requireForwardValues(t, original, "X-Debug-Route", "first", "second")
	requireForwardValues(t, updated, "X-Debug-Route", "first", "second")
	want := []registrationTestBinding{{
		target: "sip:device@192.0.2.10", expires: Expiry{Seconds: 30, Present: true}, q: 700, qPresent: true,
	}}
	if got := registrationTestBindings(t, original); !slices.Equal(got, want) ||
		registrationTestExpires(t, original) != (Expiry{Seconds: 120, Present: true}) || registrationTestExpires(t, updated).Present {
		t.Fatalf("independent prepared fields = contacts %+v, original expiry %+v, updated expiry %+v", got, registrationTestExpires(t, original), registrationTestExpires(t, updated))
	}
}

func TestRegistrationConfigurationRejectsInvalidAddresses(t *testing.T) {
	e := newEndpointTest(t, sipforge.Config{})
	t.Cleanup(func() { _ = e.Close() })
	invalidContact, err := sip.NewGenericHeader([]byte("Contact"), []byte("<sip:>"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*Options)
	}{
		{"registrar syntax", func(o *Options) { o.RegistrarText = []byte("sip:") }},
		{"registrar userinfo", func(o *Options) { o.RegistrarText = []byte("sip:alice@example.test") }},
		{"From", func(o *Options) { o.FromText = []byte("<sip:>") }},
		{"To", func(o *Options) { o.ToText = []byte("<sip:>") }},
		{"Contact", func(o *Options) {
			o.Contacts = []sip.Header{invalidContact}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := registrationTestOptions(t, "sip:registrar.example.test")
			tc.edit(&options)
			if client, err := NewClient(e, options); client != nil || !errors.Is(err, ErrInvalidURI) {
				t.Fatalf("new registration client with invalid %s accepted %t, error %v", tc.name, client != nil, err)
			}
		})
	}
}

func TestRegistrationPreparationContactReplacementAndUnregister(t *testing.T) {
	e := newEndpointTest(t, sipforge.Config{})
	t.Cleanup(func() { _ = e.Close() })
	options := registrationTestOptions(t, "sip:registrar.example.test")
	const a, b, c = "sip:a@example.test", "sip:b@example.test", "sip:c@example.test"
	options.Contacts = registrationTestContacts(t, "<"+a+">;expires=30;q=0.3", "<"+b+">")
	client := registrationTestNew(t, e, options)

	queryOptions := options
	queryOptions.Contacts = nil
	query := registrationTestPrepare(t, registrationTestNew(t, e, queryOptions), Update).Message()
	if got := registrationTestBindings(t, query); len(got) != 0 || registrationTestExpires(t, query).Present {
		t.Fatalf("binding query = Contact %+v, Expires %+v", got, registrationTestExpires(t, query))
	}

	defaultExpiry := Expiry{Seconds: 120, Present: true}
	zero := Expiry{Present: true}
	if err := client.SetExpiration(defaultExpiry); err != nil {
		t.Fatal(err)
	}
	first := registrationTestPrepare(t, client, Update).Message()
	firstWant := []registrationTestBinding{
		{target: a, expires: Expiry{Seconds: 30, Present: true}, q: 300, qPresent: true},
		{target: b},
	}
	if got := registrationTestBindings(t, first); !slices.Equal(got, firstWant) || registrationTestExpires(t, first) != defaultExpiry {
		t.Fatalf("positive REGISTER = Contact %+v, Expires %+v", got, registrationTestExpires(t, first))
	}

	targeted := registrationTestPrepare(t, client, Unregister).Message()
	got := registrationTestBindings(t, targeted)
	if len(got) != 2 || got[0].target != a || got[1].target != b {
		t.Fatalf("targeted removal Contact = %+v", got)
	}
	for _, contact := range got {
		expiry := contact.expires
		if !expiry.Present {
			expiry = registrationTestExpires(t, targeted)
		}
		if expiry != zero {
			t.Fatalf("targeted removal of %s has effective expiry %+v", contact.target, expiry)
		}
	}

	wildcard := registrationTestPrepare(t, client, UnregisterAll).Message()
	if got := registrationTestBindings(t, wildcard); !slices.Equal(got, []registrationTestBinding{{wildcard: true}}) || registrationTestExpires(t, wildcard) != zero {
		t.Fatalf("all-bindings removal = Contact %+v, Expires %+v", got, registrationTestExpires(t, wildcard))
	}

	if err := client.SetContacts(registrationTestContacts(t, "<"+b+">", "<"+c+">;q=0.9")...); err != nil {
		t.Fatal(err)
	}
	update := registrationTestPrepare(t, client, Update).Message()
	got = registrationTestBindings(t, update)
	if len(got) != 3 || got[0].target != b || got[1] != (registrationTestBinding{target: c, q: 900, qPresent: true}) || got[2].target != a || got[2].expires != zero {
		t.Fatalf("replacement Contact = %+v", got)
	}
	if err := client.SetContacts(); err != nil {
		t.Fatal(err)
	}
	empty := registrationTestPrepare(t, client, Update).Message()
	got = registrationTestBindings(t, empty)
	var removed []string
	for _, contact := range got {
		if contact.expires != zero {
			t.Fatalf("empty replacement Contact = %+v", got)
		}
		removed = append(removed, contact.target)
	}
	slices.Sort(removed)
	if !slices.Equal(removed, []string{a, b, c}) {
		t.Fatalf("empty replacement removed %q; want all unresolved removals", removed)
	}
}
