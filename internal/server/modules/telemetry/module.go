package telemetry

import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure"
	"github.com/developers-homelab/qalum/internal/server/modules/telemetry/application"
	"github.com/developers-homelab/qalum/internal/server/modules/telemetry/contracts"
	telemetrydb "github.com/developers-homelab/qalum/internal/server/modules/telemetry/database"
)

// Module is Qalum's Tunnel Session Telemetry bounded context module.
// It exports ONLY contracts.SessionLedgerPort (never repositories).
type Module struct {
	module.Base
}

// NewModule constructs the telemetry module descriptor.
func NewModule() *Module {
	return &Module{
		Base: module.Base{
			Name:    "qalum.telemetry",
			Version: "0.1.0",
		},
	}
}

// DependsOn declares the compile-time module DAG edges.
func (m *Module) DependsOn() []module.Ref {
	return []module.Ref{
		module.Of[foundation.Module](),
		module.Of[exposure.Module](),
	}
}

// MigrationSource returns the 3-dialect Goose migration source owned by modules/telemetry.
func MigrationSource(engine dbport.Engine) foundation.MigrationSource {
	return telemetrydb.MigrationSource(engine)
}

// Configure registers module-private repositories and exports SessionLedgerPort.
func (m *Module) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).
		Singleton(func(stack *foundation.Stack) *telemetrydb.Store {
			return telemetrydb.NewStore(stack.DB.Dialect)
		}).
		Singleton(application.NewService).
		Export(module.Contract[contracts.SessionLedgerPort]()).
		Err()
}

// WireDirect constructs SessionLedgerPort directly for tests and wiring.
func WireDirect(stack *foundation.Stack) contracts.SessionLedgerPort {
	store := telemetrydb.NewStore(stack.DB.Dialect)
	return application.NewService(stack, store)
}
