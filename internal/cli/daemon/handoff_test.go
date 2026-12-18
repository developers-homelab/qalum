package daemon

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// handoffDaemon is a daemon holding these tunnels, without running any.
func handoffDaemon(t *testing.T, specs ...TunnelSpec) *Daemon {
	t.Helper()
	t.Setenv("QALUM_CONFIG_HOME", t.TempDir())
	d := &Daemon{tunnels: map[string]*tunnel{}}
	for _, s := range specs {
		d.tunnels[s.Name] = newTunnel(s)
	}
	return d
}

func TestARestartSortsTheLiveTunnelsByWhoBringsThemBack(t *testing.T) {
	// CD-130: detached with the stored key -> the next daemon; attached -> its
	// client; an API key, a Remote command, an attached stack -> nobody, with why.
	d := handoffDaemon(t,
		TunnelSpec{Name: "web", Server: "work", App: "web", ServicePort: 3000, Detach: true, DeviceKeyID: "k1"},
		TunnelSpec{Name: "fg", Server: "work", App: "fg", ServicePort: 3001},
		TunnelSpec{Name: "ci", Server: "work", App: "ci", ServicePort: 3002, Detach: true, Token: "pthk_x"},
		TunnelSpec{Name: "rm", Server: "work", App: "rm", ServicePort: 3003, Detach: true, Origin: OriginRemote},
		TunnelSpec{Name: "shop-web", Server: "work", App: "shop", ServicePort: 3004, Stack: "shop", StackConnection: "web"},
		TunnelSpec{Name: "shop-api", Server: "work", App: "api", ServicePort: 3005, Detach: true, Stack: "shop", StackConnection: "api"},
		TunnelSpec{Name: "dead", Server: "work", App: "dead", ServicePort: 3006, Detach: true},
	)
	d.tunnels["dead"].state = StateFailed

	h, res := d.planHandoff()

	want := ShutdownResult{
		Restored: []string{"shop-api", "web"},
		Reattach: []string{"fg"},
		NotRestored: []ShutdownNotRestored{
			{Name: "ci", ReasonCode: NotRestoredToken},
			{Name: "rm", ReasonCode: NotRestoredRemote},
			{Name: "shop-web", ReasonCode: NotRestoredAttachedStack},
		},
	}
	if !reflect.DeepEqual(res, want) {
		t.Fatalf("result = %+v\nwant     %+v", res, want)
	}
	if !reflect.DeepEqual(h.Attached, []string{"fg"}) {
		t.Fatalf("handoff attached = %v, want [fg]", h.Attached)
	}
	if len(h.Tunnels) != 2 || h.Tunnels[0].Name != "shop-api" || h.Tunnels[0].Stack != "shop" ||
		h.Tunnels[0].StackConnection != "api" || h.Tunnels[1].Name != "web" {
		t.Fatalf("handoff tunnels = %+v, want shop-api (still the stack's) and web", h.Tunnels)
	}
}

func TestARestartWithNothingOpenAnswersEmptyListsNotNull(t *testing.T) {
	// A client in another language reads arrays, not null.
	_, res := handoffDaemon(t).planHandoff()
	b, _ := json.Marshal(res)
	if string(b) != `{"restored":[],"reattach":[],"not_restored":[]}` {
		t.Fatalf("answer = %s", b)
	}
}

func TestTheHandoffNeverCarriesAKey(t *testing.T) {
	// The daemon writes no key to disk: a tunnel brought back presents the
	// stored device key, found again by the next daemon.
	d := handoffDaemon(t, TunnelSpec{Name: "web", Server: "work", App: "web", ServicePort: 3000,
		Detach: true, DeviceKeyID: "secret-key-id", KeyDir: "secret-key-dir", Token: "",
		Credential: &CredentialSpec{Kind: CredentialStored}})
	h, _ := d.planHandoff()
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"secret-key-id", "secret-key-dir", "credential", "token"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("the handoff carries %q: %s", leak, b)
		}
	}
	if spec := h.Tunnels[0].spec(); spec.Credential != nil || spec.Token != "" || !spec.Detach {
		t.Fatalf("brought back as %+v, want detached with the stored credential", spec)
	}
}

func TestTheHandoffKeepsTheTunnelAsItRunsNow(t *testing.T) {
	// An automatic port where follow has the service now, and inspection as
	// `inspect --enable` last left it -- not as the tunnel was first opened.
	d := handoffDaemon(t, TunnelSpec{Name: "web", Server: "work", App: "web", ServiceHost: "127.0.0.1",
		ServicePort: 3000, Detach: true, Auto: &AutoSpec{Dir: "/src/web", PID: 10, Process: "node"},
		AcceptRandom: true, ServiceProtocol: "http", Scope: ScopeGlobal})
	tn := d.tunnels["web"]
	tn.autoHost, tn.autoPort, tn.autoPID, tn.autoProc = "127.0.0.1", 5173, 22, "vite"
	d.inspects = map[string]*inspectHolder{}
	d.attachInspect(tn)
	tn.store.SetEnabled(true)

	h, _ := d.planHandoff()
	got := h.Tunnels[0]
	if got.ServicePort != 5173 || got.Auto == nil || got.Auto.PID != 22 || got.Auto.Process != "vite" || got.Auto.Dir != "/src/web" {
		t.Fatalf("auto port = %d %+v, want 5173 by vite (22) under /src/web", got.ServicePort, got.Auto)
	}
	if got.Inspect == nil || !got.Inspect.Enabled {
		t.Fatalf("inspect = %+v, want enabled", got.Inspect)
	}
	if !got.AcceptRandom || got.ServiceProtocol != "http" || got.Scope != ScopeGlobal {
		t.Fatalf("handoff = %+v, lost what the tunnel was opened with", got)
	}
}

func TestTheHandoffIsTakenOnce(t *testing.T) {
	d := handoffDaemon(t, TunnelSpec{Name: "web", Server: "work", App: "web", ServicePort: 3000, Detach: true},
		TunnelSpec{Name: "fg", Server: "work", App: "fg", ServicePort: 3001})
	h, _ := d.planHandoff()
	if err := d.saveHandoff(h); err != nil {
		t.Fatal(err)
	}
	got := d.takeHandoff()
	if got == nil || len(got.Tunnels) != 1 || got.Tunnels[0].Name != "web" || len(got.Attached) != 1 {
		t.Fatalf("taken %+v, want web handed over and fg attached", got)
	}
	if again := d.takeHandoff(); again != nil {
		t.Fatalf("taken a second time: %+v", again)
	}
}

func TestARestartWithNothingToHandOverClearsAnOldHandoff(t *testing.T) {
	// One left by a restart whose new daemon never started is not acted on
	// by a later restart that hands over nothing.
	d := handoffDaemon(t, TunnelSpec{Name: "web", Server: "work", App: "web", ServicePort: 3000, Detach: true})
	h, _ := d.planHandoff()
	if err := d.saveHandoff(h); err != nil {
		t.Fatal(err)
	}
	empty, _ := (&Daemon{tunnels: map[string]*tunnel{}}).planHandoff()
	if err := d.saveHandoff(empty); err != nil {
		t.Fatal(err)
	}
	if got := d.takeHandoff(); got != nil {
		t.Fatalf("an old handoff survived an empty restart: %+v", got)
	}
}
