package registration

import (
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/internal/registrationbridge"
	"github.com/sipforge/sipforge-go/internal/requestfields"
	"github.com/sipforge/sipforge-go/sip"
)

// NewClient creates a client with independent registration
// identity and binding storage. Keep options stable until it returns.
func NewClient(endpoint *sipforge.Endpoint, options Options) (*Client, error) {
	const op = "create registration client"
	port := endpoint.RegistrationPort(registrationbridge.Key{})
	if err := port.Check(); err != nil {
		return nil, endpointError(op, "", err)
	}
	cfg, err := prepareRegistrationConfiguration(port.TransportBytes(), options)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	method, _ := sip.BorrowMethod([]byte("REGISTER"))
	cseq, err := port.CSeq(0, false, method)
	if err != nil {
		return nil, endpointError(op, "", err)
	}
	sequence, _, _ := cseq.CSeq()
	return &Client{
		endpoint: endpoint, port: port, config: cfg, callID: string(requestfields.NewIdentifier()),
		digest: options.Digest, nextCSeq: sequence,
	}, nil
}

func prepareRegistrationConfiguration(limit int, options Options) (registrationConfiguration, error) {
	var cfg registrationConfiguration
	registrar, err := registrationRegistrar(options.Registrar, options.RegistrarText)
	if err != nil {
		return cfg, err
	}
	from, err := registrationParty("From", sip.HeaderFrom, options.From, options.FromText)
	if err != nil {
		return cfg, err
	}
	to, err := registrationParty("To", sip.HeaderTo, options.To, options.ToText)
	if err != nil {
		return cfg, err
	}
	toAddress, _ := to.Address()
	if _, tagged := toAddress.Tag(); tagged {
		return cfg, fmt.Errorf("%w: REGISTER To requires an untagged address of record", ErrInvalidURI)
	}
	from, err = requestfields.AppendAddressTag(from, requestfields.NewIdentifier())
	if err != nil {
		return cfg, errors.Join(ErrInvalidURI, err)
	}
	contacts, wireURIs, err := cloneRegistrationContacts(options.Contacts, limit)
	if err != nil {
		return cfg, err
	}
	if options.ContactMarker {
		if err := applyRegistrationContactMarkers(contacts, wireURIs, cfg); err != nil {
			return cfg, fmt.Errorf("%w: Contact marker: %w", ErrInvalidURI, err)
		}
	}
	if err := validateRegistrationContactSchemes(registrar, from, to, contacts, nil); err != nil {
		return cfg, err
	}
	cfg = registrationConfiguration{
		registrar: registrar.Clone(), from: from.Clone(), to: to.Clone(),
		contacts: contacts, expires: options.Expires, marker: options.ContactMarker,
	}
	return cfg, cfg.checkCapacity(limit)
}

func registrationRegistrar(target *sip.URI, text []byte) (*sip.URI, error) {
	if text != nil {
		if target != nil {
			return nil, fmt.Errorf("%w: supply one registrar representation", ErrInvalidURI)
		}
		var err error
		target, err = sip.ParseURI(text, sip.URIParseOptions{})
		if err != nil {
			return nil, fmt.Errorf("%w: registrar: %w", ErrInvalidURI, err)
		}
	}
	uri, ok := target.AsSIPURI()
	if !ok || uri.Components().User != nil {
		return nil, fmt.Errorf("%w: registrar requires a SIP or SIPS domain without user information", ErrInvalidURI)
	}
	if _, err := target.WriteToBuffer(nil, sip.SIPURIWriteOptions{ProtocolField: sip.SIPURIProtocolRequest}); err != nil && !errors.Is(err, io.ErrShortBuffer) {
		return nil, fmt.Errorf("%w: registrar: %w", ErrInvalidURI, err)
	}
	return target, nil
}

func registrationParty(name string, kind sip.HeaderType, header sip.Header, text []byte) (sip.Header, error) {
	parsed, err := requestfields.InputHeader(name, kind, header, text, true, sip.SIPURIProtocolFromTo)
	if err != nil {
		return sip.Header{}, errors.Join(ErrInvalidURI, err)
	}
	address, _ := parsed.Address()
	if _, ok := address.URI().AsSIPURI(); !ok {
		return sip.Header{}, fmt.Errorf("%w: %s requires a SIP or SIPS address", ErrInvalidURI, name)
	}
	return parsed, nil
}

// SetContacts replaces the active Contacts. Omitted prior bindings are
// staged for removal and are included in subsequent updates until a
// successful attempt confirms the removal or the binding is configured again.
func (r *Client) SetContacts(contacts ...sip.Header) error {
	const op = "set registration contacts"
	if err := r.prepareConfigurationEdit(); err != nil {
		return endpointError(op, "", err)
	}
	owned, wireURIs, err := cloneRegistrationContacts(contacts, r.port.TransportBytes())
	if err != nil {
		return endpointError(op, "", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.destroyed {
		return endpointError(op, "", ErrDestroyed)
	}
	cfg := r.config
	if cfg.marker {
		if err := applyRegistrationContactMarkers(owned, wireURIs, cfg); err != nil {
			return endpointError(op, "", fmt.Errorf("%w: Contact marker: %w", ErrInvalidURI, err))
		}
	}
	cfg.contacts = owned
	revision := r.revision
	cfg.removals, revision, err = registrationRemovedContacts(r.config, wireURIs, revision)
	if err != nil {
		return endpointError(op, "", err)
	}
	if err := cfg.checkCapacity(r.port.TransportBytes()); err != nil {
		return endpointError(op, "", err)
	}
	if err := validateRegistrationContactSchemes(cfg.registrar, cfg.from, cfg.to, cfg.contacts, cfg.removals); err != nil {
		return endpointError(op, "", err)
	}
	r.config, r.revision = cfg, revision
	return nil
}

func registrationRemovedContacts(previous registrationConfiguration, current []*sip.URI, revision uint64) ([]registrationRemoval, uint64, error) {
	var removals []registrationRemoval
	for _, prior := range previous.removals {
		uri, err := registrationWireContactURI(prior.header)
		if err != nil {
			return nil, revision, err
		}
		if !registrationContainsContact(current, uri) {
			removals = append(removals, prior)
		}
	}
	for _, prior := range previous.contacts {
		uri, err := registrationWireContactURI(prior)
		if err != nil {
			return nil, revision, err
		}
		if registrationContainsContact(current, uri) {
			continue
		}
		if revision == math.MaxUint64 {
			return nil, revision, sipforge.ErrEndpointCapacity
		}
		header, err := replaceRegistrationContactExpiry(prior, 0)
		if err != nil {
			return nil, revision, err
		}
		revision++
		removals = append(removals, registrationRemoval{header: header, generation: revision})
	}
	return removals, revision, nil
}

func cloneRegistrationContacts(contacts []sip.Header, limit int) ([]sip.Header, []*sip.URI, error) {
	if !chargeRegistrationHeaders(&limit, contacts) {
		return nil, nil, sipforge.ErrEndpointCapacity
	}
	owned := make([]sip.Header, 0, len(contacts))
	wireURIs := make([]*sip.URI, 0, len(contacts))
	for _, header := range contacts {
		address, ok := header.Address()
		if header.Type() != sip.HeaderContact || !ok || address.Wildcard() {
			return nil, nil, fmt.Errorf("%w: expected an ordinary Contact", ErrInvalidURI)
		}
		if err := requestfields.ValidateAddress(header, sip.SIPURIProtocolRegistrationContact); err != nil {
			return nil, nil, fmt.Errorf("%w: Contact: %w", ErrInvalidURI, err)
		}
		uri, err := registrationWireContactURI(header)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: Contact: %w", ErrInvalidURI, err)
		}
		if !registrationContainsContact(wireURIs, uri) {
			owned = append(owned, header.Clone())
			wireURIs = append(wireURIs, uri)
		}
	}
	return owned, wireURIs, nil
}

func registrationContainsContact(contacts []*sip.URI, target *sip.URI) bool {
	return slices.ContainsFunc(contacts, func(candidate *sip.URI) bool {
		return candidate.Match(target, sip.SIPURIMatchOptions{Protocol: true})
	})
}

func validateRegistrationContactSchemes(registrar *sip.URI, from, to sip.Header, active []sip.Header, removals []registrationRemoval) error {
	var ordinary, secure bool
	record := func(header sip.Header) {
		address, _ := header.Address()
		if address.URI().Scheme() == "sips" {
			secure = true
		} else {
			ordinary = true
		}
	}
	for _, header := range active {
		record(header)
	}
	for _, removal := range removals {
		record(removal.header)
	}
	if !ordinary && !secure {
		return nil
	}
	if ordinary && secure {
		return fmt.Errorf("%w: REGISTER cannot combine SIPS and other Contacts", ErrInvalidURI)
	}
	scheme := "sip"
	if secure {
		scheme = "sips"
	}
	if registrar.Scheme() != scheme {
		return fmt.Errorf("%w: REGISTER Contacts require a %s registrar", ErrInvalidURI, scheme)
	}
	fromAddress, _ := from.Address()
	toAddress, _ := to.Address()
	if fromAddress.URI().Scheme() != scheme || toAddress.URI().Scheme() != scheme {
		return fmt.Errorf("%w: REGISTER Contacts require %s From and To addresses", ErrInvalidURI, scheme)
	}
	return nil
}

func registrationMessageContacts(message *sip.Message) ([]sip.Header, error) {
	var contacts []sip.Header
	for start := 0; ; {
		index, header, present := message.FindHeaderByName([]byte("Contact"), []byte("m"), start)
		if !present {
			return contacts, nil
		}
		start = index + 1
		var err error
		contacts, err = appendRegistrationContacts(contacts, header)
		if err != nil {
			return nil, err
		}
	}
}

func appendRegistrationContacts(contacts []sip.Header, header sip.Header) ([]sip.Header, error) {
	if header.Type() == sip.HeaderContact {
		return append(contacts, header), nil
	}
	row := append([]byte("Contact: "), header.Value()...)
	contacts, err := sip.ParseHeaderList(contacts, row, sip.HeaderListOptions{StopOnError: true})
	if err != nil {
		return nil, fmt.Errorf("%w: Contact: %w", ErrInvalidRequest, err)
	}
	return contacts, nil
}

func validateRegistrationWireContacts(registrar *sip.URI, from, to sip.Header, message *sip.Message) error {
	contacts, err := registrationMessageContacts(message)
	if err != nil {
		return err
	}
	for _, header := range contacts {
		address, ok := header.Address()
		if !ok {
			return ErrInvalidRequest
		}
		if address.Wildcard() {
			expiry, err := registrationInterval(message, "Expires", sip.HeaderExpires)
			if err != nil || len(contacts) != 1 || !expiry.Present || expiry.Seconds != 0 {
				return fmt.Errorf("%w: wildcard registration removal requires one Contact and Expires 0", ErrInvalidRequest)
			}
			return nil
		}
		if err := requestfields.ValidateAddress(header, sip.SIPURIProtocolRegistrationContact); err != nil {
			return fmt.Errorf("%w: Contact: %w", ErrInvalidRequest, err)
		}
	}
	if err := validateRegistrationContactSchemes(registrar, from, to, contacts, nil); err != nil {
		return errors.Join(ErrInvalidRequest, err)
	}
	return nil
}

// SetExpiration replaces the default requested expiry. Per-Contact expiry
// parameters keep precedence. An absent value omits the Expires field.
func (r *Client) SetExpiration(expiry Expiry) error {
	const op = "set registration expiry"
	if err := r.prepareConfigurationEdit(); err != nil {
		return endpointError(op, "", err)
	}
	err := r.editConfiguration(func(cfg *registrationConfiguration) { cfg.expires = expiry })
	return endpointError(op, "", err)
}

// SetRoutes replaces the ordered Route list with owned copies. Supplying no
// routes clears the list.
func (r *Client) SetRoutes(routes ...sip.Header) error {
	const op = "set registration routes"
	if err := r.prepareConfigurationEdit(); err != nil {
		return endpointError(op, "", err)
	}
	limit := r.port.TransportBytes()
	if !chargeRegistrationHeaders(&limit, routes) {
		return endpointError(op, "", sipforge.ErrEndpointCapacity)
	}
	owned := make([]sip.Header, 0, len(routes))
	for _, header := range routes {
		address, ok := header.Address()
		if header.Type() != sip.HeaderRoute || !ok {
			return endpointError(op, "", ErrInvalidRequest)
		}
		if _, ok := address.URI().AsSIPURI(); !ok {
			return endpointError(op, "", ErrInvalidURI)
		}
		if err := requestfields.ValidateAddress(header, sip.SIPURIProtocolRoute); err != nil {
			return endpointError(op, "", errors.Join(ErrInvalidURI, err))
		}
		owned = append(owned, header.Clone())
	}
	err := r.editConfiguration(func(cfg *registrationConfiguration) { cfg.routes = owned })
	return endpointError(op, "", err)
}

// AddHeaders appends owned additional fields in supplied order. Dedicated
// configuration and preparation manage the REGISTER identity and routing fields.
func (r *Client) AddHeaders(headers ...sip.Header) error {
	const op = "add registration headers"
	if err := r.prepareConfigurationEdit(); err != nil {
		return endpointError(op, "", err)
	}
	limit := r.port.TransportBytes()
	if !chargeRegistrationHeaders(&limit, headers) {
		return endpointError(op, "", sipforge.ErrEndpointCapacity)
	}
	owned := make([]sip.Header, 0, len(headers))
	for _, header := range headers {
		if !isRegistrationExtraHeader(header) {
			return endpointError(op, "", fmt.Errorf("%w: %q is managed by REGISTER preparation", ErrInvalidRequest, header.WireName()))
		}
		owned = append(owned, header.Clone())
	}
	err := r.editConfiguration(func(cfg *registrationConfiguration) {
		if len(owned) != 0 {
			cfg.extra = append(slices.Clone(cfg.extra), owned...)
		}
	})
	return endpointError(op, "", err)
}

func isRegistrationExtraHeader(header sip.Header) bool {
	switch header.Type() {
	case sip.HeaderInvalid, sip.HeaderVia, sip.HeaderMaxForwards, sip.HeaderFrom, sip.HeaderTo,
		sip.HeaderCallID, sip.HeaderCSeq, sip.HeaderContact, sip.HeaderExpires, sip.HeaderRoute, sip.HeaderContentLength:
		return false
	}
	// A generic field can still have a standard long or compact wire name.
	switch strings.ToLower(string(header.WireName())) {
	case "via", "v", "max-forwards", "from", "f", "to", "t", "call-id", "i", "cseq", "contact", "m", "expires", "route", "content-length", "l":
		return false
	default:
		return true
	}
}

func (r *Client) prepareConfigurationEdit() error {
	if r == nil || r.endpoint == nil {
		return ErrDestroyed
	}
	return r.port.Check()
}

func (r *Client) editConfiguration(edit func(*registrationConfiguration)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.destroyed {
		return ErrDestroyed
	}
	cfg := r.config
	edit(&cfg)
	if err := cfg.checkCapacity(r.port.TransportBytes()); err != nil {
		return err
	}
	r.config = cfg
	return nil
}

func (cfg registrationConfiguration) checkCapacity(limit int) error {
	parties := [2]sip.Header{cfg.from, cfg.to}
	for _, rows := range [][]sip.Header{parties[:], cfg.contacts, cfg.routes, cfg.extra} {
		if !chargeRegistrationHeaders(&limit, rows) {
			return sipforge.ErrEndpointCapacity
		}
	}
	for _, removal := range cfg.removals {
		if !chargeRegistrationHeader(&limit, removal.header) {
			return sipforge.ErrEndpointCapacity
		}
	}
	return nil
}

func chargeRegistrationHeaders(limit *int, headers []sip.Header) bool {
	for _, header := range headers {
		if !chargeRegistrationHeader(limit, header) {
			return false
		}
	}
	return true
}

func chargeRegistrationHeader(limit *int, header sip.Header) bool {
	const delimiters = 4 // Colon, space and CRLF.
	for _, size := range [...]int{len(header.WireName()), len(header.Value()), delimiters} {
		if size > *limit {
			return false
		}
		*limit -= size
	}
	return true
}

// confirmRegistrationRemovalsLocked retires only removals in a successful
// draft. A later configuration edit can create another removal of the same URI.
func (r *Client) confirmRegistrationRemovalsLocked(generations []uint64) {
	if len(generations) == 0 || len(r.config.removals) == 0 {
		return
	}
	// Preparation can retain a read-only slice snapshot outside the lock.
	remaining := slices.Clone(r.config.removals)
	r.config.removals = slices.DeleteFunc(remaining, func(removal registrationRemoval) bool {
		return slices.Contains(generations, removal.generation)
	})
}
