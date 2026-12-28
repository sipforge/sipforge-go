package transfer

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/sipforge/sipforge-go"
	"github.com/sipforge/sipforge-go/event"
	"github.com/sipforge/sipforge-go/sip"
)

const defaultExpires uint32 = 3600

// ReferEvent presents a validated REFER to the application. Request is
// borrowed through the callback. ReferTo is an owned URI. TargetDialog is
// populated only when the complete Target-Dialog field identifies a live
// dialog. Policy and the referenced action belong to the application.
type ReferEvent struct {
	Request      *sipforge.ReceiveContext
	ReferTo      *sip.URI
	TargetDialog sipforge.DialogKey
}

// ServiceOptions configures the endpoint transfer service.
type ServiceOptions struct {
	// OnRefer may claim a valid request by returning true. Otherwise the
	// request continues to downstream modules. Independent requests may
	// invoke the callback concurrently.
	OnRefer func(*Service, ReferEvent) bool
}

// Service connects one endpoint's dialog and event services for REFER.
// Its lifetime is that of the endpoint registration.
type Service struct {
	events   *event.Service
	endpoint *sipforge.Endpoint
	onRefer  func(*Service, ReferEvent) bool
}

// Register enables REFER on the endpoint and registers its implicit event
// package. Call it once for the supplied event service, outside endpoint
// callbacks.
func Register(events *event.Service, options ServiceOptions) (*Service, error) {
	endpoint := events.Endpoint()
	if endpoint == nil {
		return nil, sipforge.ErrEndpointClosed
	}
	s := &Service{events: events, endpoint: endpoint, onRefer: options.OnRefer}
	method, _ := sip.BorrowMethod([]byte("REFER"))
	_, err := endpoint.RegisterModule(sipforge.Module{
		Name: "sipforge.transfer.refer",
		Start: func(*sipforge.Endpoint) error {
			return events.RegisterExtensionPackage(event.Package{
				Name: "refer", DefaultExpires: defaultExpires, MediaTypes: []string{MediaType},
				Notifier: true, AllowForks: true, ImplicitOnly: true,
			}, []byte("tdialog"), method)
		},
		ReceiveRequest: s.receive,
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) receive(in *sipforge.ReceiveContext) bool {
	message := in.Message()
	if message == nil || !message.IsRequest() || string(message.Method().Token()) != "REFER" {
		return false
	}
	if key, err := in.DialogKey(); err == nil {
		if row, ok := singletonField(message, func(name []byte) bool { return bytes.EqualFold(name, []byte("CSeq")) }); ok {
			if seq, method, ok := row.CSeq(); ok && method.Equal(message.Method()) {
				s.endpoint.WithDialog(key, func(dialog *sipforge.Dialog) { dialog.NoteIncomingRefer(seq) })
			}
		}
	}
	row, ok := receivedField(in, referToName)
	uri, err := ParseReferTo(row.Value())
	if !ok || err != nil {
		s.rejectRefer(in)
		return true
	}
	if s.onRefer == nil {
		return false
	}
	request := ReferEvent{Request: in, ReferTo: uri}
	if row, ok := receivedField(in, targetDialogName); ok {
		key := parseTargetDialog(row.Value())
		s.endpoint.WithDialog(key, func(*sipforge.Dialog) { request.TargetDialog = key })
	}
	return s.onRefer(s, request)
}

func (s *Service) rejectRefer(in *sipforge.ReceiveContext) {
	timeout := s.endpoint.TransactionTimers().TD
	if tx := in.Transaction(); tx != nil {
		out, err := s.endpoint.NewResponse(in, 400, "")
		if err == nil {
			result, pending, sendErr := tx.SendResponse(context.Background(), out)
			if sendErr == nil && result.Err == nil {
				if pending {
					retireUnansweredRefer(tx, timeout)
				}
				return
			}
			if sendErr != nil {
				out.Release()
			}
		}
		retireUnansweredRefer(tx, 0)
		return
	}
	// An automatic refusal has no application owner to retry a failed write.
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	_, pending, err := s.endpoint.RespondStateful(ctx, in, 400, "", nil, nil, sipforge.StatefulResponseOptions{
		OnEvent: func(tx *sipforge.Transaction, change sipforge.TransactionEvent) {
			if change.Kind == sipforge.TransactionTransportFailure {
				retireUnansweredRefer(tx, 0)
			}
			if change.Kind == sipforge.TransactionTransportFailure ||
				change.Kind == sipforge.TransactionTransmit && change.StatusCode >= 200 ||
				change.State == sipforge.TransactionTerminated || change.State == sipforge.TransactionDestroyed {
				cancel()
			}
		},
	})
	if err != nil || !pending {
		cancel()
	}
	if errors.Is(err, sipforge.ErrTransactionsDisabled) {
		_, _, _ = s.endpoint.Respond(context.Background(), in, 400, "", nil, nil, sipforge.ResponseSendOptions{}, nil)
	}
}

func retireUnansweredRefer(tx *sipforge.Transaction, delay time.Duration) {
	if err := tx.TerminateUnansweredAfter(delay, 500); errors.Is(err, sipforge.ErrEndpointCapacity) {
		_ = tx.TerminateUnansweredAfter(0, 500)
	}
}
