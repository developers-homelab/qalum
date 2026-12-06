package stack

import (
	"errors"
	"strings"
	"testing"
)

func names(cs []Connection) string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name
	}
	return strings.Join(out, ",")
}

// A file whose order differs from its dependencies:
// web needs api and auth; api needs db; jobs and docs need nothing.
const layered = `connections:
  web:
    servicePort: 1
    dependsOn: [api, auth]
  docs:
    servicePort: 2
  api:
    servicePort: 3
    dependsOn: [db]
  auth:
    servicePort: 4
  db:
    servicePort: 5
    profiles: [data]
  debug:
    servicePort: 6
    profiles: [debug]
    dependsOn: [web]
`

// ST-004: after what it depends on; those ready together in file order.
func TestOrderIsByDependencyThenFileOrder(t *testing.T) {
	f := mustParse(t, layered)
	if got := names(f.Order()); got != "docs,auth,db,api,web,debug" {
		t.Fatalf("Order = %s", got)
	}
}

// ST-005.
func TestWhichConnectionsAnUpOpens(t *testing.T) {
	f := mustParse(t, layered)
	for _, tc := range []struct {
		name            string
		conns, profiles []string
		want            string
	}{
		// Those without profiles, and what they need: db has a profile
		// and comes anyway, for api.
		{"the default set", nil, nil, "docs,auth,db,api,web"},
		{"a profile adds its connections", nil, []string{"debug"}, "docs,auth,db,api,web,debug"},
		{"an unknown profile adds nothing", nil, []string{"nope"}, "docs,auth,db,api,web"},
		{"named ones only, with their dependencies", []string{"api"}, nil, "db,api"},
		{"a named one with a profile opens", []string{"debug"}, nil, "auth,db,api,web,debug"},
		{"profiles do not widen a named set", []string{"docs"}, []string{"debug"}, "docs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.Select(tc.conns, tc.profiles)
			if err != nil {
				t.Fatal(err)
			}
			if names(got) != tc.want {
				t.Fatalf("Select = %s, want %s", names(got), tc.want)
			}
		})
	}
}

func TestSelectingAConnectionTheFileDoesNotHaveIsRefused(t *testing.T) {
	f := mustParse(t, layered)
	_, err := f.Select([]string{"api", "nope"}, nil)
	var u *UnknownConnectionError
	if !errors.As(err, &u) || u.Name != "nope" {
		t.Fatalf("err = %v", err)
	}
}
