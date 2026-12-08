package application

import (
	"context"
	"log/slog"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/telemetry/contracts"
	telemetrydb "github.com/developers-homelab/qalum/internal/server/modules/telemetry/database"
)

// Service implements contracts.SessionLedgerPort and projects tunnel lifecycle
// events from modules/exposure into durable qalum_sessions rows.
type Service struct {
	stack  *foundation.Stack
	store  *telemetrydb.Store
	logger *slog.Logger
}

// NewService constructs the telemetry service and subscribes to exposure events.
func NewService(stack *foundation.Stack, store *telemetrydb.Store) *Service {
	s := &Service{
		stack:  stack,
		store:  store,
		logger: slog.Default(),
	}
	s.subscribeEvents()
	return s
}

func (s *Service) subscribeEvents() {
	if s.stack == nil || s.stack.Events == nil {
		return
	}
	foundation.Subscribe(s.stack.Events, func(ctx context.Context, ev exposurecontracts.TunnelOpenedEvent) {
		if err := s.handleOpened(ctx, ev); err != nil && s.logger != nil {
			s.logger.Error("telemetry: failed to record opened session", "session_id", ev.SessionID, "error", err)
		}
	})
	foundation.Subscribe(s.stack.Events, func(_ context.Context, ev exposurecontracts.TunnelClosedEvent) {
		// Use a fresh bounded context: the channel's request context is typically
		// already canceled when the tunnel unwinds (AUD-002).
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.handleClosed(closeCtx, ev); err != nil && s.logger != nil {
			s.logger.Error("telemetry: failed to record closed session", "session_id", ev.SessionID, "error", err)
		}
	})
}

func (s *Service) handleOpened(ctx context.Context, ev exposurecontracts.TunnelOpenedEvent) error {
	if ev.SessionID == "" {
		return nil
	}
	if ctx == nil || ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		if ev.Reclaimed {
			n, err := s.store.UpdateOnReclaim(work, ev.SessionID)
			if err != nil {
				return err
			}
			if n > 0 {
				return nil
			}
		}
		return s.store.Insert(work, &contracts.SessionRecord{
			ID:                     ev.SessionID,
			PrincipalID:            ev.PrincipalID,
			PrincipalLabelSnapshot: ev.PrincipalLabel,
			CredentialID:           ev.CredentialID,
			RequestedPrefix:        ev.RequestedPrefix,
			AllocatedPrefix:        ev.AllocatedPrefix,
			StartedAt:              ev.StartedAt,
			ClientAddress:          ev.ClientAddress,
			ClientAddressTrusted:   ev.ClientAddressTrusted,
		})
	})
}

func (s *Service) handleClosed(ctx context.Context, ev exposurecontracts.TunnelClosedEvent) error {
	if ev.SessionID == "" {
		return nil
	}
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return err
	}
	endedAt := ev.EndedAt
	if endedAt.IsZero() {
		endedAt = s.stack.Clock()
	}
	return s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return s.store.UpdateOnClose(work, ev.SessionID, endedAt, ev.Reason, ev.BytesIn, ev.BytesOut, ev.Requests)
	})
}

// GetSession returns one session record by ID.
func (s *Service) GetSession(ctx context.Context, id string) (*contracts.SessionRecord, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var rec *contracts.SessionRecord
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		rec, e = s.store.GetByID(work, id)
		return e
	})
	return rec, err
}

// ListSessions returns one newest-first keyset page of session history.
func (s *Service) ListSessions(ctx context.Context, f contracts.SessionFilter) (*contracts.SessionPage, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return nil, err
	}
	var page *contracts.SessionPage
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		page, e = s.store.List(work, f)
		return e
	})
	return page, err
}

// CountSessionsByPrincipal returns the total number of session rows for principalID.
func (s *Service) CountSessionsByPrincipal(ctx context.Context, principalID string) (int, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return 0, err
	}
	var count int
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		var e error
		count, e = s.store.CountByPrincipal(work, principalID)
		return e
	})
	return count, err
}

// ReconcileOpenSessions stamps orphaned open rows on startup after an unclean stop (AUD-002).
func (s *Service) ReconcileOpenSessions(ctx context.Context, reason string) error {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return err
	}
	return s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return s.store.ReconcileOpen(work, s.stack.Clock(), reason)
	})
}

// PruneBefore deletes closed sessions ended before cutoff (AUD-014).
func (s *Service) PruneBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	sysCtx, err := s.stack.BindSystem(ctx)
	if err != nil {
		return 0, err
	}
	var removed int64
	err = s.stack.UOW.Within(sysCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		var e error
		removed, e = s.store.PruneBefore(work, cutoff)
		return e
	})
	return removed, err
}

var _ contracts.SessionLedgerPort = (*Service)(nil)
