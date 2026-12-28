package transport

import (
	"github.com/sipforge/sipforge-go/internal/transportlistener"
	"github.com/sipforge/sipforge-go/internal/transportpolicy"
)

// ErrClosed indicates that the transport handle no longer permits work.
var ErrClosed = transportpolicy.ErrClosed

// TCPListener owns one bound listener and its accept work.
type TCPListener = transportlistener.TCP

// TLSListener owns one bound listener and its authenticated accept work.
type TLSListener = transportlistener.TLS
