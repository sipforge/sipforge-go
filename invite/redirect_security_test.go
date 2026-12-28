package invite

import (
	"testing"

	"github.com/sipforge/sipforge-go"
)

func TestRedirectTLSForTargetKeepsOnlyMatchingPolicy(t *testing.T) {
	policy, err := sipforge.NewTLSClientPolicy(sipforge.TLSClientOptions{
		ExpectedIdentity: "first.example.test",
		ServerName:       "first.example.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		reference string
		want      *sipforge.TLSClientPolicy
	}{
		{reference: "FIRST.EXAMPLE.TEST.", want: policy},
		{reference: "second.example.test"},
		{reference: "127.0.0.1"},
		{reference: ""},
	} {
		if got := redirectTLSForTarget(policy, test.reference); got != test.want {
			t.Errorf("TLS policy retained for reference %q = %t, want %t", test.reference, got != nil, test.want != nil)
		}
	}
}
