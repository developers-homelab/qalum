//go:build integration

package audit

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/db"
	"github.com/developers-homelab/qalum/internal/db/dbtest"
	"github.com/developers-homelab/qalum/internal/db/ent"
	"github.com/developers-homelab/qalum/internal/db/ent/auditevent"
)

// Some tests have to do what the audit trail exists to catch: change a row
// behind the client's back. They write SQL against the handle, with ? for
// parameters, and rebind it for the database the run is on.

type rawDB struct{ db *sql.DB }

func raw(store *db.Store) rawDB { return rawDB{store.DB} }

func (r rawDB) Exec(q string, args ...any) (sql.Result, error) { return r.db.Exec(rebind(q), args...) }
func (r rawDB) Query(q string, args ...any) (*sql.Rows, error) { return r.db.Query(rebind(q), args...) }
func (r rawDB) QueryRow(q string, args ...any) *sql.Row        { return r.db.QueryRow(rebind(q), args...) }

// rebind rewrites ? parameters as $1, $2, ... for PostgreSQL.
func rebind(q string) string {
	if dbtest.Backend() != "postgres" {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// idAt is the id of the n-th audit row (from 0) in chain order.
func idAt(t *testing.T, store *db.Store, n int) string {
	t.Helper()
	id, err := store.Ent.AuditEvent.Query().Order(ent.Asc(auditevent.FieldSeq)).Offset(n).FirstID(context.Background())
	if err != nil {
		t.Fatalf("id of audit row %d: %v", n, err)
	}
	return id
}
