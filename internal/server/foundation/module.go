package foundation

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Module is Qalum's panGOlin infrastructure module wrapping the 9 Generic
// Subdomains assembled in *Stack.
type Module struct {
	module.Base
	Stack *Stack
}

// NewModule constructs a foundation.Module holding an opened Stack.
func NewModule(stack *Stack) *Module {
	return &Module{
		Base: module.Base{
			Name:    "qalum.foundation",
			Version: "0.1.0",
		},
		Stack: stack,
	}
}

// Configure registers and exports *Stack, uow.UnitOfWorkManager, *EventBus, and
// panGOlin's scope.RegistryKey for downstream Qalum bounded context modules.
func (m *Module) Configure(b module.RootBuilder) error {
	if m == nil || m.Stack == nil {
		return errors.New("foundation.Module requires a non-nil Stack")
	}
	for k, v := range map[string]string{
		"uow.default_timeout":        "30s",
		"uow.cleanup_timeout":        "5s",
		"uow.hook_timeout":           "2s",
		"uow.max_requires_new_depth": "4",
	} {
		if err := b.SetDefault(k, v); err != nil {
			return err
		}
	}
	stack := m.Stack
	reg := module.Register(b.Services()).
		Singleton(func() *Stack { return stack }).
		Export(module.Service[*Stack]()).
		Singleton(func() *EventBus { return stack.Events }).
		Export(module.Service[*EventBus]())
	if err := reg.Err(); err != nil {
		return err
	}
	if err := b.Provide(di.Provider{
		Key:      module.Contract[uow.UnitOfWorkManager](),
		Lifetime: di.Singleton,
		Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
			return stack.UOW, nil, nil
		},
	}); err != nil {
		return err
	}
	if err := b.Services().Export(module.Contract[uow.UnitOfWorkManager]()); err != nil {
		return err
	}
	return b.Provide(di.Provider{
		Key:      scope.RegistryKey,
		Lifetime: di.Singleton,
		Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
			return stack.Tenant.Registry(), nil, nil
		},
	})
}
