package modules

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/developers-homelab/qalum/internal/server/foundation"
	"github.com/developers-homelab/qalum/internal/server/modules/access"
	accesscontracts "github.com/developers-homelab/qalum/internal/server/modules/access/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/exposure"
	exposurecontracts "github.com/developers-homelab/qalum/internal/server/modules/exposure/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/remote"
	remotecontracts "github.com/developers-homelab/qalum/internal/server/modules/remote/contracts"
	"github.com/developers-homelab/qalum/internal/server/modules/telemetry"
	telemetrycontracts "github.com/developers-homelab/qalum/internal/server/modules/telemetry/contracts"
)

// ResolvedContracts holds all exported bounded-context ports resolved through
// panGOlin's sealed DI container once kernel/runtime.StartRoot completes.
type ResolvedContracts struct {
	Access      accesscontracts.AccessService
	Verifier    accesscontracts.TunnelCredentialVerifier
	Settings    accesscontracts.SettingsService
	Exposure    exposurecontracts.ExposurePort
	LiveTunnels exposurecontracts.LiveTunnelQueryPort
	Telemetry   telemetrycontracts.SessionLedgerPort
	Remote      remotecontracts.RemotePairingService
	RemoteAuth  remotecontracts.RemoteAuthenticator
	RemoteHub   remotecontracts.RemoteCommandPort
}

// UserRoot closes Qalum's compile-time bounded context module DAG for
// panGOlin's kernel/runtime.StartRoot and tools/archguard.
type UserRoot struct {
	module.Base
	Contracts ResolvedContracts
}

// NewUserRoot constructs Qalum's root composition module.
func NewUserRoot() *UserRoot {
	return &UserRoot{
		Base: module.Base{
			Name:    "qalum.root",
			Version: "0.1.0",
		},
	}
}

// DependsOn declares all Qalum bounded context modules in the acyclic DAG.
func (m *UserRoot) DependsOn() []module.Ref {
	return []module.Ref{
		module.Of[foundation.Module](),
		module.Of[access.Module](),
		module.Of[exposure.Module](),
		module.Of[telemetry.Module](),
		module.Of[remote.Module](),
	}
}

// Start resolves all exported bounded-context contracts from the sealed DI graph.
func (m *UserRoot) Start(ctx context.Context, rt module.Runtime) error {
	r := rt.Services()
	var err error
	if m.Contracts.Access, err = resolveContract[accesscontracts.AccessService](ctx, r); err != nil {
		return err
	}
	if m.Contracts.Verifier, err = resolveContract[accesscontracts.TunnelCredentialVerifier](ctx, r); err != nil {
		return err
	}
	if m.Contracts.Settings, err = resolveContract[accesscontracts.SettingsService](ctx, r); err != nil {
		return err
	}
	if m.Contracts.Exposure, err = resolveContract[exposurecontracts.ExposurePort](ctx, r); err != nil {
		return err
	}
	if m.Contracts.LiveTunnels, err = resolveContract[exposurecontracts.LiveTunnelQueryPort](ctx, r); err != nil {
		return err
	}
	if m.Contracts.Telemetry, err = resolveContract[telemetrycontracts.SessionLedgerPort](ctx, r); err != nil {
		return err
	}
	if m.Contracts.Remote, err = resolveContract[remotecontracts.RemotePairingService](ctx, r); err != nil {
		return err
	}
	if m.Contracts.RemoteAuth, err = resolveContract[remotecontracts.RemoteAuthenticator](ctx, r); err != nil {
		return err
	}
	if m.Contracts.RemoteHub, err = resolveContract[remotecontracts.RemoteCommandPort](ctx, r); err != nil {
		return err
	}
	return nil
}

func resolveContract[T any](ctx context.Context, r di.Resolver) (T, error) {
	return module.Resolve[T](ctx, r)
}

// AllMigrations returns the Goose migration sources owned by all Qalum modules
// (5000001+ across PostgreSQL, MySQL 8.4, and SQLite).
func AllMigrations(engine dbport.Engine) []foundation.MigrationSource {
	return []foundation.MigrationSource{
		access.MigrationSource(engine),
		telemetry.MigrationSource(engine),
		remote.MigrationSource(engine),
	}
}
