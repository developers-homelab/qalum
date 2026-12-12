package foundation

import (
	"context"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
)

// scopedAuthorizer keeps policy reads inside the caller's scoped transaction.
// PostgreSQL FORCE RLS cannot see tenant grants through an unscoped connection.
type scopedAuthorizer struct {
	base    policy.Authorizer
	manager uow.UnitOfWorkManager
}

func (a scopedAuthorizer) Authorize(ctx context.Context, permission string) error {
	if _, ok := uow.Current(ctx); ok {
		return a.base.Authorize(ctx, permission)
	}
	return a.manager.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
		return a.base.Authorize(work, permission)
	})
}
