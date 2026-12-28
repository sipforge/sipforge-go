module github.com/sipforge/sipforge-go/logging/zap

go 1.25.0

require (
	github.com/sipforge/sipforge-go v0.1.0-rc.1
	go.opentelemetry.io/otel/trace v1.15.0
	go.uber.org/zap v1.27.0
)

require (
	go.opentelemetry.io/otel v1.15.0 // indirect
	go.uber.org/multierr v1.10.0 // indirect
)

replace github.com/sipforge/sipforge-go => ../..
