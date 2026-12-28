// Package endpoint assembles live SIP endpoints from transport, routing,
// transaction and dialog services. Use NewEndpoint with Config to set up
// service limits, module dispatch and diagnostics. Close the endpoint to
// retire its services and join owned work.
//
// The root github.com/sipforge/sipforge-go package exposes the endpoint entry
// points and types for applications that use the root import path.
package endpoint
