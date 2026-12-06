package db

import (
	"context"
	"fmt"

	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/hook"
)

// AUD-010 -- the audit trail is append-only -- used to live in two database
// triggers. A trigger is SQL a given dialect has to be taught separately, so
// the rule now lives here, on the one client every store goes through.
//
// What this is, and is not: it refuses an update or delete issued through
// the typed client, which is every path this program has. It does not stop
// someone holding the database handle from running a statement of their own;
// the hash chain (AUD-011) is what notices that afterwards, and on PostgreSQL
// and MySQL the application role should hold INSERT and SELECT on audit_event
// only.

// auditRetentionKey marks a context as the retention job's.
type auditRetentionKey struct{}

// AllowAuditRetention returns a context under which deleting audit rows is
// permitted. AUD-013's retention job is the one sanctioned deletion path, so
// the window in which history can be shortened is the code that calls this and
// nothing else. It does not permit updates.
func AllowAuditRetention(ctx context.Context) context.Context {
	return context.WithValue(ctx, auditRetentionKey{}, true)
}

// rejectAuditRewrites is a mutation hook on the AuditEvent client.
func rejectAuditRewrites(next ent.Mutator) ent.Mutator {
	return hook.AuditEventFunc(func(ctx context.Context, m *ent.AuditEventMutation) (ent.Value, error) {
		switch {
		case m.Op().Is(ent.OpUpdate | ent.OpUpdateOne):
			return nil, fmt.Errorf("audit_event is append-only (AUD-010): update refused")
		case m.Op().Is(ent.OpDelete | ent.OpDeleteOne):
			if allowed, _ := ctx.Value(auditRetentionKey{}).(bool); !allowed {
				return nil, fmt.Errorf("audit_event is append-only (AUD-010): delete refused outside the retention job")
			}
		}
		return next.Mutate(ctx, m)
	})
}
