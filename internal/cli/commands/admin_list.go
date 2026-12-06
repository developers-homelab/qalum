package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/spf13/cobra"
)

// admin_list.go walks the pages of a console listing (CN-042, CD-111).
//
// Every list the server answers is paged. A command that printed the first
// page and stopped showed 50 users out of 61, exited 0 and said nothing --
// with --json too, where a script has no way to notice the rest is missing.

// adminPageSize is the page size the CLI asks for: the most the server hands
// out at once, so a listing takes as few round trips as it can.
const adminPageSize = 200

// adminList fetches every page of path and prints them as one response: the
// first page's object with key holding all the items and next_cursor empty,
// which is the shape a single page that happened to hold everything has.
func adminList(cmd *cobra.Command, path string, query url.Values, key string) error {
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	q.Set("limit", strconv.Itoa(adminPageSize))

	var first map[string]json.RawMessage
	items := []json.RawMessage{}
	seen := map[string]bool{}
	for {
		body, err := adminRequest(cmd, http.MethodGet, path, q, nil)
		if err != nil {
			return err
		}
		var page map[string]json.RawMessage
		if err := json.Unmarshal(body, &page); err != nil {
			return fmt.Errorf("%s: the server did not answer JSON: %w", path, err)
		}
		if raw, ok := page[key]; ok && string(raw) != "null" {
			var batch []json.RawMessage
			if err := json.Unmarshal(raw, &batch); err != nil {
				return fmt.Errorf("%s: %q is not a list: %w", path, key, err)
			}
			items = append(items, batch...)
		}
		if first == nil {
			first = page
		}
		var next string
		if raw, ok := page["next_cursor"]; ok {
			_ = json.Unmarshal(raw, &next)
		}
		if next == "" {
			break
		}
		// A cursor handed back twice would loop for ever. It is a server
		// fault, and saying so beats hanging.
		if seen[next] {
			return exitErr{msg: fmt.Sprintf("%s: the server returned the same page cursor twice", path),
				code: exitcode.Unspecified}
		}
		seen[next] = true
		q.Set("cursor", next)
	}

	merged, err := json.Marshal(items)
	if err != nil {
		return err
	}
	first[key] = merged
	if _, ok := first["next_cursor"]; ok {
		first["next_cursor"] = json.RawMessage(`""`)
	}
	out, err := json.Marshal(first)
	if err != nil {
		return err
	}
	return printAdmin(cmd, out)
}

// Headers of the audit export (AUD-014): the body is records and nothing else,
// so whether another page follows is said beside it.
const (
	headerNextCursor = "X-Qalum-Next-Cursor"
	headerTruncated  = "X-Qalum-Truncated"
)

// adminAuditExport writes every page of the export to stdout as it arrives.
// A server that cut the export short without saying where to continue -- one
// from before the cursor existed -- is reported as a failure after what it did
// send, so a script never mistakes part of the trail for all of it.
func adminAuditExport(cmd *cobra.Command, query url.Values) error {
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	out := cmd.OutOrStdout()
	seen := map[string]bool{}
	for {
		header, body, err := adminRequestWithHeader(cmd, http.MethodGet, "admin/audit/export", q, nil)
		if err != nil {
			return err
		}
		if _, err := out.Write(body); err != nil {
			return err
		}
		next := header.Get(headerNextCursor)
		if next == "" {
			if header.Get(headerTruncated) == "true" {
				return exitErr{msg: tr("admin.audit.export.truncated"), code: exitcode.Unspecified}
			}
			return nil
		}
		if seen[next] {
			return exitErr{msg: "admin/audit/export: the server returned the same page cursor twice",
				code: exitcode.Unspecified}
		}
		seen[next] = true
		q.Set("cursor", next)
	}
}
