package invite

import (
	"context"

	"github.com/sipforge/sipforge-go"
)

func (s *Service) receiveSessionRequest(in *sipforge.ReceiveContext) bool {
	if in.Message() != nil && isUpdate(in.Message().Method()) && s.updateEnabled.Load() {
		s.answerDialogRequestRejection(in, in.Transaction(), 481)
		return true
	}
	if in.Message() == nil || !reliableMethod(in.Message().Method()) || !s.reliableEnabled.Load() {
		return s.receiveSessionCancel(in)
	}
	if s.receiveReliablePRACKFallback(in) {
		return true
	}

	code := 481
	if _, _, _, err := parseRAck(in.Message()); err != nil {
		code = 400
	}
	s.answerDialogRequestRejection(in, in.Transaction(), code)
	return true
}

func (s *Service) answerDialogRequestRejection(in *sipforge.ReceiveContext, tx *sipforge.Transaction, code int) {
	ctx, cancel := s.dialogRejectionDeadline(tx)
	if tx == nil {
		_, pending, err := s.endpoint.RespondStateful(ctx, in, code, "", nil, nil, sipforge.StatefulResponseOptions{
			OnEvent: func(tx *sipforge.Transaction, event sipforge.TransactionEvent) {
				if event.Kind == sipforge.TransactionTransportFailure {
					retireUnansweredRequest(tx)
				}
				if event.State == sipforge.TransactionCompleted || event.State == sipforge.TransactionTerminated ||
					event.State == sipforge.TransactionDestroyed {
					cancel()
				}
			},
		})
		if err != nil || !pending {
			cancel()
		}
		return
	}

	out, err := s.endpoint.NewResponse(in, code, "")
	if err != nil {
		cancel()
		retireUnansweredRequest(tx)
		return
	}
	result, pending, err := tx.SendResponse(ctx, out)
	if err != nil || !pending {
		cancel()
	}
	if err != nil {
		out.Release()
	}
	if err != nil || result.Err != nil {
		retireUnansweredRequest(tx)
	}
}

// A response already associated with another usage has no completion
// callback here. Its retained transaction remains available to the deadline
// so that unfinished response routing cannot leave Trying behind.
func (s *Service) dialogRejectionDeadline(tx *sipforge.Transaction) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), s.endpoint.TransactionTimers().TD)
	hold := tx.Retain()
	if hold == nil {
		return ctx, cancel
	}
	stop := context.AfterFunc(ctx, func() {
		defer hold.Release()
		defer cancel()
		retireUnansweredRequest(hold)
	})
	return ctx, func() {
		if stop() {
			hold.Release()
		}
		cancel()
	}
}

func retireUnansweredRequest(tx *sipforge.Transaction) {
	if state := tx.Info().State; state == sipforge.TransactionTrying || state == sipforge.TransactionProceeding {
		retirePeerBYE(tx)
	}
}
