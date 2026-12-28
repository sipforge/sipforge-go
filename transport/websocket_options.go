package transport

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sipforge/sipforge-go/internal/socket"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
)

// WebSocketDialOptions configures the HTTP upgrade for a single authority.
// Keep supplied cookies immutable during validation and acquisition.
type WebSocketDialOptions struct {
	TLS           *TLSClientPolicy
	FrameTimeout  time.Duration
	Origin        string
	Cookies       []*http.Cookie
	Authorization string
}

// WebSocketServerOptions configures a dedicated HTTP/1.1 upgrade listener.
// Empty Path selects /. Zero HandshakeTimeout selects 10 seconds. MaxPending
// bounds accepts and authorization workers. Zero selects 16. Origins are
// snapshotted. TLS enables WSS and requires server credentials.
type WebSocketServerOptions struct {
	Path             string
	Published        PublishedAddress
	AllowedOrigins   []string
	Authorize        WebSocketAuthorizeFunc
	HandshakeTimeout time.Duration
	FrameTimeout     time.Duration
	MaxPending       int
	TLS              *TLSServerOptions
}

// WebSocketUpgradeError reports an unsuccessful HTTP upgrade without
// including the URL, peer-supplied response body or challenge contents in its
// error string. Challenges, when present, belong to the result. TLS describes
// the local TLS attempt independently of HTTP acceptance.
type WebSocketUpgradeError struct {
	Status     int
	Challenges []string
	TLS        TLSInfo
	cause      error
}

func (e *WebSocketUpgradeError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("SIP WebSocket upgrade failed with HTTP status %d", e.Status)
	}
	return "SIP WebSocket upgrade failed"
}

// Unwrap exposes the underlying cancellation or transport condition.
func (e *WebSocketUpgradeError) Unwrap() error { return e.cause }

// ParseWebSocketURL validates an absolute WS or WSS URL. The returned URL
// owns the original HTTP authority and escaped request target.
func ParseWebSocketURL(raw string) (*url.URL, error) {
	if len(raw) > webSocketHeaderBytes || strings.Contains(raw, "#") {
		return nil, errors.New("invalid WebSocket URL")
	}
	u, err := url.Parse(raw)
	if err != nil || validateWebSocketURL(u) != nil {
		return nil, errors.New("invalid WebSocket URL")
	}
	return u, nil
}

func validateWebSocketURL(u *url.URL) error {
	if u == nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Opaque != "" || u.User != nil || u.OmitHost || u.Fragment != "" || u.RawFragment != "" || strings.Contains(u.Host, "%") {
		return errors.New("invalid WebSocket URL")
	}
	if !ValidPublishedHost(u.Hostname()) || strings.HasSuffix(u.Host, ":") || len(u.String()) > webSocketHeaderBytes || !validWebSocketHeader(u.RawQuery) || strings.ContainsAny(u.RawQuery, " \t#") {
		return errors.New("invalid WebSocket URL authority or resource")
	}
	if port := u.Port(); port != "" {
		if value, err := strconv.ParseUint(port, 10, 16); err != nil || value == 0 {
			return errors.New("invalid WebSocket URL port")
		}
	}
	return ValidateWebSocketPath(u.EscapedPath())
}

// ValidateWebSocketPath validates an escaped HTTP origin path. A zero value
// is allowed and selects the default resource /. Queries are supplied by URLs.
func ValidateWebSocketPath(path string) error {
	if path == "" {
		return nil
	}
	u, err := url.ParseRequestURI(path)
	if err != nil || !strings.HasPrefix(path, "/") || len(path) > webSocketHeaderBytes || u.EscapedPath() != path || strings.ContainsAny(path, "?#") {
		return errors.New("invalid WebSocket HTTP path")
	}
	return nil
}

// ValidateWebSocketDial checks the URL and credential settings without I/O.
func ValidateWebSocketDial(u *url.URL, options WebSocketDialOptions) error {
	if err := validateWebSocketURL(u); err != nil {
		return err
	}
	if options.FrameTimeout < 0 {
		return errors.New("invalid WebSocket frame timeout")
	}
	if options.TLS != nil {
		if u.Scheme != "wss" {
			return errors.New("WS does not accept a TLS policy")
		}
		policy := transportpolicy.Backend((*transportpolicy.Client)(options.TLS))
		if err := policy.ValidateWebSocketAuthority(u.Hostname()); err != nil {
			return err
		}
	}
	if options.Origin != "" {
		if _, ok := webSocketOrigin(options.Origin); !ok {
			return errors.New("invalid WebSocket Origin")
		}
	}
	if !validWebSocketHeader(options.Authorization) {
		return errors.New("invalid WebSocket Authorization header")
	}
	bytes := len(u.String()) + len(options.Origin) + len(options.Authorization)
	for _, cookie := range options.Cookies {
		if cookie == nil || cookie.Valid() != nil {
			return errors.New("invalid WebSocket cookie")
		}
		bytes += len(cookie.Name) + len(cookie.Value) + 4
		if bytes > webSocketHeaderBytes {
			return errors.New("WebSocket upgrade exceeds header size limit")
		}
	}
	if bytes > webSocketHeaderBytes {
		return errors.New("WebSocket upgrade exceeds header size limit")
	}
	return nil
}

func validWebSocketHeader(value string) bool {
	if len(value) > webSocketHeaderBytes {
		return false
	}
	for i := 0; i < len(value); i++ {
		if b := value[i]; b == 0x7f || b < ' ' && b != '\t' {
			return false
		}
	}
	return true
}

func webSocketOrigin(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.Path != "" || u.RawPath != "" || strings.Contains(raw, "#") {
		return "", false
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", false
	}
	if validateWebSocketURL(u) != nil {
		return "", false
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "wss" {
			port = "443"
		}
	}
	number, _ := strconv.ParseUint(port, 10, 16)
	host := strings.ToLower(u.Hostname())
	if addr, err := netip.ParseAddr(host); err == nil {
		host = addr.String()
	}
	return u.Scheme + "://" + host + ":" + strconv.FormatUint(number, 10), true
}

func webSocketServerPolicy(options *TLSServerOptions) (*socket.TLSServerPolicy, error) {
	if options == nil {
		return nil, nil
	}
	if len(options.Certificate.Certificate) == 0 || options.Certificate.PrivateKey == nil {
		return nil, errors.New("WSS requires a server certificate")
	}
	return socket.NewTLSServerPolicy(socket.TLSServerOptions{
		TLSOptions: transportpolicy.SocketOptions(options.TLSOptions), Certificate: options.Certificate,
		ClientRoots: options.ClientRoots, RequireClientCertificate: options.RequireClientCertificate,
		Verify: transportpolicy.SocketVerify(options.Verify),
	})
}
