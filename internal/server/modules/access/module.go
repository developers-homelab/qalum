package access

import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access/application"
	"github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	accessdb "github.com/developers-homelab/qalum/internal/server/modules/access/database"
)

// Module is Qalum's Access & Identity Governance bounded context module.
// It exports ONLY public contracts from modules/access/contracts (never repositories).
type Module struct {
	module.Base
}

// NewModule constructs the access module descriptor.
func NewModule() *Module {
	return &Module{
		Base: module.Base{
			Name:    "qalum.access",
			Version: "0.1.0",
		},
	}
}

// DependsOn declares the compile-time module DAG edge to foundation.
func (m *Module) DependsOn() []module.Ref {
	return []module.Ref{module.Of[foundation.Module]()}
}

// MigrationSource returns the 3-dialect Goose migration source owned by modules/access.
func MigrationSource(engine dbport.Engine) foundation.MigrationSource {
	return accessdb.MigrationSource(engine)
}

// Configure registers module-private repositories and exports public contracts.
func (m *Module) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).
		Singleton(func(stack *foundation.Stack) *accessdb.Store {
			return accessdb.NewStore(stack.DB.Dialect)
		}).
		Singleton(application.NewSettingsService).
		Export(module.Contract[contracts.SettingsService]()).
		Singleton(application.NewService).
		Export(module.Contract[contracts.AccessService]()).
		Export(module.Contract[contracts.TunnelCredentialVerifier]()).
		Err()
}

// WireDirect constructs the access contracts directly for standalone tools (e.g. seedadmin) and tests.
func WireDirect(stack *foundation.Stack) (contracts.AccessService, contracts.TunnelCredentialVerifier, contracts.SettingsService, error) {
	meta := accessdb.NewStore(stack.DB.Dialect)
	settingsSvc := application.NewSettingsService(stack)
	svc, err := application.NewService(stack, meta, settingsSvc)
	if err != nil {
		return nil, nil, nil, err
	}
	return svc, svc, settingsSvc, nil
}
