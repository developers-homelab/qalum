//go:build integration

package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// inspect_paging_test.go covers CD-112: the inspector page's request list is
// one page at a time, newest first, filtered on the daemon.

type exchangePage struct {
	Exchanges []struct {
		ID   int64  `json:"id"`
		Path string `json:"path"`
	} `json:"exchanges"`
	NextCursor string `json:"next_cursor"`
}

func listPage(t *testing.T, b *http.Client, base string, query url.Values) (int, exchangePage) {
	t.Helper()
	u := base + "api/tunnels/demo/exchanges"
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	resp, err := b.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var page exchangePage
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatalf("not a page: %v (%s)", err, raw)
		}
	}
	return resp.StatusCode, page
}

func TestTheInspectorListPagesNewestFirstAndFiltersOnTheDaemon(t *testing.T) {
	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, inspectingSpec("demo", 3000))
	for i := 1; i <= 5; i++ {
		recordGet(t, d, "demo", fmt.Sprintf("/item/%d", i))
	}
	recordGet(t, d, "demo", "/other")
	web := startWeb(t, c, freePort(t))
	b := browser(t)
	get(t, b, web.Login, nil)

	// Newest first, two at a time, to the end.
	var ids []int64
	q := url.Values{"limit": {"2"}}
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("paging did not end")
		}
		status, page := listPage(t, b, web.URL, q)
		if status != http.StatusOK || len(page.Exchanges) > 2 {
			t.Fatalf("page = %d %+v", status, page)
		}
		for _, e := range page.Exchanges {
			ids = append(ids, e.ID)
		}
		if page.NextCursor == "" {
			break
		}
		q.Set("cursor", page.NextCursor)
	}
	if fmt.Sprint(ids) != "[6 5 4 3 2 1]" {
		t.Fatalf("pages walked %v, want every request once, newest first", ids)
	}

	// The filter covers every recorded request, not one page of them.
	status, page := listPage(t, b, web.URL, url.Values{"q": {"/item/"}, "limit": {"3"}})
	if status != http.StatusOK || len(page.Exchanges) != 3 || page.Exchanges[0].Path != "/item/5" || page.NextCursor == "" {
		t.Fatalf("filtered first page = %d %+v, want /item/5 /item/4 /item/3 and more", status, page)
	}
	_, rest := listPage(t, b, web.URL, url.Values{"q": {"/item/"}, "limit": {"3"}, "cursor": {page.NextCursor}})
	if len(rest.Exchanges) != 2 || rest.Exchanges[1].Path != "/item/1" || rest.NextCursor != "" {
		t.Fatalf("filtered second page = %+v, want /item/2 /item/1 and the end", rest)
	}
	for _, f := range []string{"2xx", "200", "get"} {
		if _, p := listPage(t, b, web.URL, url.Values{"q": {f}}); len(p.Exchanges) != 6 {
			t.Errorf("filter %q matched %d, want all 6", f, len(p.Exchanges))
		}
	}
	if _, p := listPage(t, b, web.URL, url.Values{"q": {"5xx"}}); len(p.Exchanges) != 0 {
		t.Errorf("filter 5xx matched %d, want none", len(p.Exchanges))
	}

	// A new request arriving between two pages does not shift the next one.
	_, first := listPage(t, b, web.URL, url.Values{"limit": {"2"}})
	recordGet(t, d, "demo", "/late")
	_, second := listPage(t, b, web.URL, url.Values{"limit": {"2"}, "cursor": {first.NextCursor}})
	if len(second.Exchanges) != 2 || second.Exchanges[0].ID != 4 {
		t.Fatalf("second page after a new request = %+v, want it to start at #4", second)
	}

	for _, bad := range []url.Values{{"limt": {"2"}}, {"limit": {"0"}}, {"cursor": {"not-a-cursor"}}} {
		if status, _ := listPage(t, b, web.URL, bad); status != http.StatusBadRequest {
			t.Errorf("%v = %d, want 400", bad, status)
		}
	}
}

func TestTheInspectorPageHasALoadMore(t *testing.T) {
	// The page shows the next page on request, and reads its filter from the
	// daemon: a list filtered in the page would only search what it loaded.
	d, sock := startDaemon(t, Config{Dial: dialConnects("demo", "demo.example.com")})
	c := dialTest(t, sock)
	connectOK(t, c, inspectingSpec("demo", 3000))
	recordGet(t, d, "demo", "/x")
	web := startWeb(t, c, freePort(t))
	b := browser(t)
	get(t, b, web.Login, nil)
	for path, want := range map[string]string{
		"":              `id="more"`,
		"assets/app.js": `readPage(state.cursor)`,
	} {
		resp, err := b.Get(web.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(raw), want) {
			t.Errorf("/%s does not contain %q", path, want)
		}
	}
}
