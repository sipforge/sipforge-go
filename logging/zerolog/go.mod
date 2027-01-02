module github.com/sipforge/sipforge-go/logging/zerolog

go 1.26.0

require (
	github.com/rs/zerolog v1.34.0
	github.com/sipforge/sipforge-go v0.1.0-rc.2
	go.opentelemetry.io/otel/trace v1.15.0
)

require (
	github.com/coder/websocket v1.8.17 // indirect
	github.com/mattn/go-colorable v0.1.13 // indirect
	github.com/mattn/go-isatty v0.0.19 // indirect
	github.com/stretchr/testify v1.12.1 // indirect
	go.opentelemetry.io/otel v1.15.0 // indirect
	golang.org/x/sys v0.12.0 // indirect
)

replace github.com/sipforge/sipforge-go => ../..
