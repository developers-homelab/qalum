package remote

import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/remote/application"
	"github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
	remotedb "github.com/developers-homelab/qalum/internal/server/modules/remote/database"
)

// Module is Qalum's Remote Pairing & Command Hub bounded context module.
// It exports ONLY public contracts from modules/remote/contracts.
type Module struct {
	module.Base
}

// NewModule constructs the remote module descriptor.
func NewModule() *Module {
	return &Module{
		Base: module.Base{
			Name:    "qalum.remote",
			Version: "0.1.0",
		},
	}
}

// DependsOn declares the compile-time module DAG edges.
func (m *Module) DependsOn() []module.Ref {
	return []module.Ref{
		module.Of[foundation.Module](),
		module.Of[access.Module](),
	}
}

// MigrationSource returns the 3-dialect Goose migration source owned by modules/remote.
func MigrationSource(engine dbport.Engine) foundation.MigrationSource {
	return remotedb.MigrationSource(engine)
}

type bundle struct {
	svc *application.Service
	hub *application.Hub
}

// Configure registers module-private repositories and exports Remote contracts.
func (m *Module) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).
		Singleton(func(stack *foundation.Stack) *remotedb.Store {
			return remotedb.NewStore(stack.DB.Dialect)
		}).
		Singleton(func(
			stack *foundation.Stack,
			store *remotedb.Store,
			accessSvc accesscontracts.AccessService,
			verifier accesscontracts.TunnelCredentialVerifier,
			settingsSvc accesscontracts.SettingsService,
		) (*bundle, error) {
			svc, hub, err := application.NewService(stack, store, accessSvc, verifier, settingsSvc)
			if err != nil {
				return nil, err
			}
			return &bundle{svc: svc, hub: hub}, nil
		}).
		Singleton(func(b *bundle) *application.Service { return b.svc }).
		Singleton(func(b *bundle) *application.Hub { return b.hub }).
		Export(module.Contract[contracts.RemotePairingService]()).
		Export(module.Contract[contracts.RemoteAuthenticator]()).
		Export(module.Contract[contracts.RemoteCommandPort]()).
		Err()
}

// WireDirect constructs the Remote contracts directly for tests and wiring.
func WireDirect(
	stack *foundation.Stack,
	accessSvc accesscontracts.AccessService,
	verifier accesscontracts.TunnelCredentialVerifier,
	settingsSvc accesscontracts.SettingsService,
) (contracts.RemotePairingService, contracts.RemoteAuthenticator, contracts.RemoteCommandPort, error) {
	store := remotedb.NewStore(stack.DB.Dialect)
	svc, hub, err := application.NewService(stack, store, accessSvc, verifier, settingsSvc)
	if err != nil {
		return nil, nil, nil, err
	}
	return svc, svc, hub, nil
}
