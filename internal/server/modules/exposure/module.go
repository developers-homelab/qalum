package exposure

import (
	"github.com/pangolin-framework/pangolin/kernel/module"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure/application"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
)

// Module is Qalum's Tunnel Exposure bounded context module (100% zero SQL).
// It exports ONLY public contracts from modules/exposure/contracts.
type Module struct {
	module.Base
}

// NewModule constructs the exposure module descriptor.
func NewModule() *Module {
	return &Module{
		Base: module.Base{
			Name:    "qalum.exposure",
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

// Configure registers the zero-SQL exposure service and exports its public ports.
func (m *Module) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).
		Singleton(application.NewService).
		Export(module.Contract[contracts.ExposurePort]()).
		Export(module.Contract[contracts.LiveTunnelQueryPort]()).
		Err()
}

// WireDirect constructs the exposure ports directly for tests and wiring.
func WireDirect(
	stack *foundation.Stack,
	verifier accesscontracts.TunnelCredentialVerifier,
	settingsSvc accesscontracts.SettingsService,
) (contracts.ExposurePort, contracts.LiveTunnelQueryPort) {
	svc := application.NewService(stack, verifier, settingsSvc)
	return svc, svc
}
