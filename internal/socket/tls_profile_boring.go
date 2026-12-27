//go:build boringcrypto

package socket

// The BoringCrypto TLS enforcement switch is private to the standard library.
// Preserve native chain verification even when that switch cannot be queried.
const tlsBoringCrypto = true
