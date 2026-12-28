package registration_test

import (
	"fmt"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/registration"
)

func ExampleNewClient() {
	endpoint, err := sipforge.NewEndpoint(sipforge.Config{EnableTransactions: true})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer endpoint.Close()

	client, err := registration.NewClient(endpoint, registration.Options{
		RegistrarText: []byte("sip:registrar.example.test"),
		FromText:      []byte("<sip:alice@example.test>"),
		ToText:        []byte("<sip:alice@example.test>"),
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

	request, err := client.PrepareRegister(registration.Update)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer request.Release()
	fmt.Println(string(request.Message().Method().Token()))
	// Output: REGISTER
}
