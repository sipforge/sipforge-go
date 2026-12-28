package sipforge_test

import (
	"fmt"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/auth"
	"github.com/sipforge/sipforge-go/dialog"
	"github.com/sipforge/sipforge-go/endpoint"
	"github.com/sipforge/sipforge-go/registration"
	"github.com/sipforge/sipforge-go/routing"
	"github.com/sipforge/sipforge-go/sip"
	"github.com/sipforge/sipforge-go/transaction"
	"github.com/sipforge/sipforge-go/transport"
)

// Constructors, handles and snapshots can cross package boundaries without
// conversion. Endpoint owns the live handles and domain packages own the
// values returned from inspection.
var (
	_ func(endpoint.Config) (*endpoint.Endpoint, error) = sipforge.NewEndpoint
	_ func(sipforge.Config) (*sipforge.Endpoint, error) = endpoint.NewEndpoint

	_ *endpoint.Transport                          = (*sipforge.Transport)(nil)
	_ *endpoint.Transaction                        = (*sipforge.Transaction)(nil)
	_ *endpoint.Dialog                             = (*sipforge.Dialog)(nil)
	_ func(*sipforge.Transaction) transaction.Info = (*sipforge.Transaction).Info
	_ func(*sipforge.Dialog) dialog.Info           = (*sipforge.Dialog).Info

	_ transport.Type    = sipforge.TransportType(0)
	_ transport.Info    = sipforge.TransportInfo{}
	_ transaction.Key   = sipforge.TransactionKey{}
	_ transaction.Info  = sipforge.TransactionInfo{}
	_ transaction.State = sipforge.TransactionState(0)
	_ dialog.Key        = sipforge.DialogKey{}
	_ dialog.Info       = sipforge.DialogInfo{}
	_ dialog.State      = sipforge.DialogState(0)
)

func ExampleEndpoint_NewClientDialog() {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer endpoint.Close()

	branch, err := endpoint.NewClientDialog(sipforge.ClientDialogOptions{
		LocalText:  []byte("<sip:alice@example.test>"),
		RemoteText: []byte("<sip:bob@example.test>"),
		TargetText: []byte("sip:bob@edge.example.test;transport=tcp"),
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer branch.Release()

	branchInfo := branch.Info()
	branchKey := branchInfo.Key
	fmt.Println("initial dialog:", branchInfo.State == dialog.Initial && branchKey.RemoteTag == "")

	out, err := branch.PrepareInvite()
	if err != nil {
		fmt.Println(err)
		return
	}
	defer out.Release()
	var target routing.Target
	target, err = out.InspectRequestRoute(sipforge.RequestRouteOptions{})
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println("next hop:", target.Host, "TCP:", target.Transport.Type == transport.TCP)

	tx, err := branch.NewInviteTransaction(out, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer tx.Release()
	key := tx.Info().Key
	if !endpoint.WithTransaction(key, func(found *sipforge.Transaction) {
		info := found.Info()
		fmt.Println(info.Key.Method(), "awaiting send:", info.State == transaction.Null)
	}) {
		fmt.Println("transaction is unavailable")
	}

	// Output:
	// initial dialog: true
	// next hop: edge.example.test TCP: true
	// INVITE awaiting send: true
}

func ExampleSendContext_PrepareInitialDigest() {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer endpoint.Close()

	digest, err := auth.NewDigestClient(auth.DigestClientOptions{
		Initial: &auth.DigestInitialAuthorization{Realm: "example.test", Algorithm: auth.DigestSHA256},
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	err = digest.SetCredentials([]auth.DigestCredential{
		{Realm: "example.test", Username: "alice", Password: []byte("example-only")},
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	client, err := registration.NewClient(endpoint, registration.Options{
		RegistrarText: []byte("sip:registrar.example.test"),
		FromText:      []byte("<sip:alice@example.test>"),
		ToText:        []byte("<sip:alice@example.test>"),
		Digest:        digest,
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer func() {
		if err := client.Destroy(true); err != nil {
			fmt.Println(err)
		}
	}()

	out, err := client.PrepareRegister(registration.Update)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer out.Release()
	if err := out.PrepareInitialDigest(digest); err != nil {
		fmt.Println(err)
		return
	}
	message := out.Message()
	_, _, hasAuthorization := message.FindHeaderByType(sip.HeaderAuthorization, 0)
	fmt.Println(string(message.Method().Token()), "initial authorization:", hasAuthorization)

	// Output:
	// REGISTER initial authorization: true
}
