package commands

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/config"
	"github.com/developers-homelab/qalum/internal/cli/daemon"
	"github.com/developers-homelab/qalum/internal/cli/exitcode"
	"github.com/developers-homelab/qalum/internal/cli/inspect"
	"github.com/developers-homelab/qalum/internal/cli/interactive"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// inspect_cmds.go implements `qalum inspect` and `qalum replay`
// (CD-100..CD-109): what a tunnel's requests looked like, and sending one to
// the application again. The daemon keeps the record (it forwards the
// requests); these commands only ask it.

// detailBodyLines is how much of a body the detail view prints before saying
// how to see the rest.
const (
	detailBodyLines = 40
	detailBodyChars = 4000
)

type inspectOpts struct {
	jsonOut, follow        bool
	status, path           string
	last                   int
	enable, disable, clear bool
	body                   string
	raw, curl              bool
	web, revoke, noOpen    bool
	port                   int
}

func newInspectCmd() *cobra.Command {
	var o inspectOpts
	c := &cobra.Command{
		Use:   "inspect [name] [id]",
		Short: "Show the requests a tunnel forwarded",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 2 {
				return usageError("inspect <name> [id]")
			}
			if o.web {
				if len(args) > 1 {
					return usageError("inspect --web")
				}
				return inspectWeb(cmd, o)
			}
			args, err := argsOrAsk(cmd, args, usageError("inspect <name> [id]"), chooseTunnel)
			if err != nil {
				return err
			}
			name := args[0]
			controls := 0
			for _, on := range []bool{o.enable, o.disable, o.clear} {
				if on {
					controls++
				}
			}
			switch {
			case controls > 1:
				return usageError(tr("inspect.controlsExclusive"))
			case controls == 1:
				if len(args) > 1 {
					return usageError("inspect <name> --enable|--disable|--clear")
				}
				action := map[bool]string{o.enable: "enable", o.disable: "disable", o.clear: "clear"}[true]
				return inspectControl(cmd, name, action, o.jsonOut)
			}
			if o.body != "" && o.body != "req" && o.body != "resp" {
				return usageError(tr("inspect.bodyWhich"))
			}
			if len(args) == 2 {
				id, err := strconv.ParseInt(strings.TrimPrefix(args[1], "#"), 10, 64)
				if err != nil || id <= 0 {
					return usageError(tr("inspect.badID", "Value", quoted(args[1])))
				}
				return inspectOne(cmd, name, id, o)
			}
			if o.body != "" || o.raw || o.curl {
				return usageError(tr("inspect.needsID"))
			}
			if o.follow {
				return inspectFollow(cmd, name, o)
			}
			return inspectList(cmd, name, o)
		},
	}
	f := c.Flags()
	f.BoolVar(&o.jsonOut, "json", false, "emit JSON output")
	f.BoolVarP(&o.follow, "follow", "f", false, "show new requests as they finish")
	f.StringVar(&o.status, "status", "", "only these statuses, such as 5xx, 404 or 2xx,4xx")
	f.StringVar(&o.path, "path", "", "only paths containing this text")
	f.IntVarP(&o.last, "last", "n", 0, "only the most recent N requests")
	f.BoolVar(&o.enable, "enable", false, "start recording a running tunnel's requests")
	f.BoolVar(&o.disable, "disable", false, "stop recording, keeping what was recorded")
	f.BoolVar(&o.clear, "clear", false, "forget every recorded request")
	f.StringVar(&o.body, "body", "", "print only one body, req or resp, as received")
	f.BoolVar(&o.raw, "raw", false, "show bodies as received, without decompressing or laying out")
	f.BoolVar(&o.curl, "curl", false, "print a curl command that sends the request again")
	f.BoolVar(&o.web, "web", false, "open the inspector page in a browser")
	f.BoolVar(&o.revoke, "revoke", false, "with --web: sign every browser out of the inspector page")
	f.BoolVar(&o.noOpen, "no-open", false, "with --web: print the sign-in link without opening a browser")
	f.IntVar(&o.port, "port", 0, "with --web: the port to start the page on (default inspectPort, or 4653)")
	return c
}

// inspectConn dials the daemon. CD-015: a read-only question never starts
// one; with none running there is nothing recorded, which is said, exit 0.
func inspectConn(cmd *cobra.Command) (*daemon.Client, bool, error) {
	c, err := dialDaemon(cmd.Context())
	if errors.Is(err, daemon.ErrNoDaemon) {
		fmt.Fprintln(os.Stderr, tr("inspect.notRunning"))
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return c, true, nil
}

// cmdContext is the command's context, or Background for a command run
// without one, as tests do.
func cmdContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// inspectRefusal words a refusal from the daemon in the user's language.
// Anything that is not a refusal goes through daemonError.
func inspectRefusal(err error, name string, id int64) error {
	var ae *daemon.APIError
	if !errors.As(err, &ae) {
		return daemonError(err)
	}
	msg := ae.Message
	switch ae.Code {
	case daemon.ErrorNoSuchTunnel:
		msg = tr("inspect.noSuchTunnel", "Name", quoted(name))
	case daemon.ErrorNoSuchExchange:
		msg = tr("inspect.noSuchExchange", "ID", id, "Name", name)
	}
	code := ae.ExitCode
	if code == 0 {
		code = exitcode.Unspecified
	}
	return exitErr{msg: msg, code: code}
}

func inspectControl(cmd *cobra.Command, name, action string, jsonOut bool) error {
	c, ok, err := inspectConn(cmd)
	if !ok {
		return err
	}
	defer c.Close()
	ctx := cmdContext(cmd)
	var st inspect.Stats
	switch action {
	case "enable":
		st, err = c.SetRecording(ctx, name, true)
	case "disable":
		st, err = c.SetRecording(ctx, name, false)
	default:
		st, err = c.ClearExchanges(ctx, name)
	}
	if err != nil {
		var ae *daemon.APIError
		if errors.As(err, &ae) && ae.Code == daemon.ErrorNoSuchTunnel && action == "enable" {
			return exitErr{msg: tr("inspect.enableNotRunning", "Name", quoted(name)), code: ae.ExitCode}
		}
		return inspectRefusal(err, name, 0)
	}
	if jsonOut {
		return emitJSON(st)
	}
	switch action {
	case "enable":
		fmt.Fprintln(os.Stderr, tr("inspect.enabled", "Name", name))
	case "disable":
		fmt.Fprintln(os.Stderr, tr("inspect.disabled", "Name", name))
	default:
		fmt.Fprintln(os.Stderr, tr("inspect.cleared", "Name", name))
	}
	return nil
}

// --- list ---

func inspectList(cmd *cobra.Command, name string, o inspectOpts) error {
	c, ok, err := inspectConn(cmd)
	if !ok {
		return err
	}
	defer c.Close()
	list, err := c.Exchanges(cmdContext(cmd), name, o.jsonOut)
	if err != nil {
		return inspectRefusal(err, name, 0)
	}
	rows := list.Summaries
	full := list.Exchanges
	for _, ex := range full {
		rows = append(rows, ex.Summary())
	}
	stats := &list.Stats
	keep, err := summaryFilter(o)
	if err != nil {
		return err
	}
	if o.jsonOut {
		out := []inspect.Exchange{}
		for _, ex := range full {
			if keep(ex.Summary()) {
				out = append(out, ex)
			}
		}
		if o.last > 0 && len(out) > o.last {
			out = out[len(out)-o.last:]
		}
		return emitJSON(out)
	}
	shown := []inspect.Summary{}
	for i := len(rows) - 1; i >= 0; i-- { // newest first
		if keep(rows[i]) {
			shown = append(shown, rows[i])
		}
		if o.last > 0 && len(shown) == o.last {
			break
		}
	}
	w := cmd.OutOrStdout()
	printInspectBanner(cmd.Context(), w, name, stats, len(rows))
	if len(rows) == 0 {
		if stats != nil && !stats.Enabled {
			fmt.Fprintln(w, "  "+tr("inspect.emptyOff", "Name", name))
		} else {
			fmt.Fprintln(w, "  "+tr("inspect.empty"))
		}
		return nil
	}
	color := useColor(w)
	table := make([][]string, 0, len(shown))
	for _, s := range shown {
		table = append(table, summaryRow(s, color))
	}
	printTable(w, inspectHeader(), table, false)
	return nil
}

func inspectHeader() []string {
	return tableHeader("table.id", "table.time", "table.method", "table.path", "table.status", "table.duration", "table.size")
}

// printInspectBanner is the line above the table: which tunnel, where it
// goes, and how full its record is.
func printInspectBanner(ctx context.Context, w io.Writer, name string, st *inspect.Stats, n int) {
	route := ""
	if rows, _, err := psRows(ctx); err == nil {
		for _, r := range rows {
			if r.Name != name {
				continue
			}
			host := r.LocalHost
			if host == "" {
				host = "127.0.0.1"
			}
			local := ""
			if r.Local != 0 {
				local = fmt.Sprintf("%s:%d", host, r.Local)
			}
			switch {
			case r.Public != "" && local != "":
				route = r.Public + " → " + local
			case local != "":
				route = local
			}
		}
	}
	parts := []string{name}
	if route != "" {
		parts = append(parts, route)
	}
	if st != nil {
		rec := tr("inspect.recording")
		if !st.Enabled {
			rec = tr("inspect.notRecording")
		}
		parts = append(parts, tr("inspect.fill", "Count", n, "Bytes", humanBytes(st.Bytes),
			"Max", humanBytes(st.Limits.MaxBytes))+" · "+rec)
	}
	fmt.Fprintf(w, "%s\n\n", strings.Join(parts, "   "))
}

// summaryFilter builds the --status / --path filter.
func summaryFilter(o inspectOpts) (func(inspect.Summary) bool, error) {
	var statuses []string
	for _, s := range strings.Split(o.status, ",") {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" {
			continue
		}
		if len(s) != 3 || strings.Trim(s, "0123456789x") != "" || s[0] == 'x' {
			return nil, usageError(tr("inspect.badStatus", "Value", quoted(s)))
		}
		statuses = append(statuses, s)
	}
	path := strings.ToLower(o.path)
	return func(s inspect.Summary) bool {
		if path != "" && !strings.Contains(strings.ToLower(s.Path+"?"+s.Query), path) {
			return false
		}
		if len(statuses) == 0 {
			return true
		}
		code := strconv.Itoa(s.Status)
		for _, want := range statuses {
			match := len(code) == 3
			for i := 0; match && i < 3; i++ {
				match = want[i] == 'x' || want[i] == code[i]
			}
			if match {
				return true
			}
		}
		return false
	}, nil
}

func summaryRow(s inspect.Summary, color bool) []string {
	path := s.Path
	if s.Query != "" {
		path += "?" + s.Query
	}
	path = middleTruncate(path, 48)
	if s.ReplayOf != 0 {
		path = fmt.Sprintf("↻%d %s", s.ReplayOf, path)
	}
	dur := "—"
	if s.Outcome.Done() {
		dur = humanDuration(s.DurationMs)
	}
	size := humanBytes(s.Size)
	if s.Messages > 0 {
		size = tr("inspect.messages", "Count", s.Messages)
	}
	return []string{
		strconv.FormatInt(s.ID, 10),
		s.Start.Local().Format("15:04:05"),
		s.Method,
		path,
		statusText(s, color),
		dur,
		size,
	}
}

// statusText is the STATUS cell: the code, coloured by class when writing
// to a terminal, or what happened instead of a response.
func statusText(s inspect.Summary, color bool) string {
	switch {
	case s.Outcome == inspect.OutcomeInFlight:
		return tr("inspect.outcome.in_flight")
	case s.Outcome == inspect.OutcomeCancelled || (s.Status == 0 && s.Outcome != inspect.OutcomeOK):
		return outcomeText(s.Outcome)
	}
	code := strconv.Itoa(s.Status)
	if s.Outcome == inspect.OutcomeAborted {
		code += " " + tr("inspect.outcome.aborted")
	}
	if !color {
		return code
	}
	c := ""
	switch {
	case s.Status >= 500:
		c = "31"
	case s.Status >= 400:
		c = "33"
	case s.Status >= 300:
		c = "36"
	case s.Status >= 200:
		c = "32"
	}
	if c == "" {
		return code
	}
	return "\x1b[" + c + "m" + code + "\x1b[0m"
}

// useColor reports whether w is a terminal and NO_COLOR is unset.
func useColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func middleTruncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	head := (max - 1) / 2
	tail := max - 1 - head
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}

func humanBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 10<<10:
		return fmt.Sprintf("%.1fK", float64(n)/1024)
	case n < 1<<20:
		return fmt.Sprintf("%dK", n>>10)
	default:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	}
}

func humanDuration(ms int64) string {
	switch {
	case ms < 1000:
		return fmt.Sprintf("%dms", ms)
	case ms < 60_000:
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	default:
		return fmt.Sprintf("%dm%02ds", ms/60_000, (ms%60_000)/1000)
	}
}

// --- follow ---

// inspectFollow prints each request as it finishes, oldest first, the way
// `tail -f` grows. A request still open after two seconds -- a stream, a
// long poll -- gets a line saying so, and another when it ends.
func inspectFollow(cmd *cobra.Command, name string, o inspectOpts) error {
	c, ok, err := inspectConn(cmd)
	if !ok {
		return err
	}
	defer c.Close()
	feed, err := c.FollowExchanges(cmdContext(cmd), name)
	if err != nil {
		return inspectRefusal(err, name, 0)
	}
	defer feed.Close()
	keep, err := summaryFilter(o)
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	color := useColor(w)
	enc := json.NewEncoder(w)

	type recvd struct {
		msg daemon.ExchangeMessage
		err error
	}
	in := make(chan recvd, 64)
	go func() {
		for {
			m, err := feed.Next()
			in <- recvd{m, err}
			if err != nil {
				return
			}
		}
	}()

	// The history first, up to the stats line that ends it.
	var history []inspect.Summary
	var stats *inspect.Stats
	for stats == nil {
		r := <-in
		if errors.Is(r.err, io.EOF) {
			return nil
		}
		if r.err != nil {
			return daemonError(r.err)
		}
		if r.msg.Summary != nil {
			history = append(history, *r.msg.Summary)
		}
		if r.msg.Stats != nil {
			stats = r.msg.Stats
		}
	}
	total := len(history)
	if o.last > 0 && len(history) > o.last {
		history = history[len(history)-o.last:]
	}
	if !o.jsonOut {
		printInspectBanner(cmd.Context(), w, name, stats, total)
	}
	// Column widths are fixed from here on, since lines are printed one at a
	// time: wide enough for the header and a typical row.
	widths := []int{4, 8, 7, 34, 6, 7, 6}
	printRow := func(cells []string) {
		var b strings.Builder
		for i, cell := range cells {
			b.WriteString(cell)
			if i == len(cells)-1 {
				break
			}
			pad := widths[i] - cellWidth(stripANSI(cell)) + 1
			if pad < 1 {
				pad = 1
			}
			b.WriteString(strings.Repeat(" ", pad))
		}
		fmt.Fprintln(w, b.String())
	}
	if !o.jsonOut {
		h := inspectHeader()
		for i := range h {
			if cw := cellWidth(h[i]); cw > widths[i] {
				widths[i] = cw
			}
		}
		printRow(h)
		for _, s := range history {
			if keep(s) {
				printRow(summaryRow(s, color))
			}
		}
	} else {
		for _, s := range history {
			if keep(s) {
				_ = enc.Encode(inspect.Event{Kind: inspect.EventEnd, Summary: &s})
			}
		}
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	open := map[int64]inspect.Summary{}
	announced := map[int64]bool{}
	for {
		select {
		case <-sigCtx.Done():
			_ = feed.Close()
			return nil
		case <-tick.C:
			for id, s := range open {
				if !announced[id] && time.Since(s.Start) > 2*time.Second && keep(s) {
					announced[id] = true
					if o.jsonOut {
						_ = enc.Encode(inspect.Event{Kind: inspect.EventBegin, Summary: &s})
					} else {
						printRow(summaryRow(s, color))
					}
				}
			}
		case r := <-in:
			if r.err != nil {
				if errors.Is(r.err, io.EOF) {
					return nil
				}
				return daemonError(r.err)
			}
			ev := r.msg.Event
			if ev == nil {
				continue
			}
			switch ev.Kind {
			case inspect.EventBegin:
				open[ev.Summary.ID] = *ev.Summary
			case inspect.EventEnd:
				delete(open, ev.Summary.ID)
				delete(announced, ev.Summary.ID)
				if !keep(*ev.Summary) {
					continue
				}
				if o.jsonOut {
					_ = enc.Encode(ev)
				} else {
					printRow(summaryRow(*ev.Summary, color))
				}
			case inspect.EventClear:
				if o.jsonOut {
					_ = enc.Encode(ev)
				} else {
					fmt.Fprintln(w, "  "+tr("inspect.cleared", "Name", name))
				}
			}
		}
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// --- one exchange ---

func fetchExchange(cmd *cobra.Command, name string, id int64) (*inspect.Exchange, bool, error) {
	c, ok, err := inspectConn(cmd)
	if !ok {
		return nil, false, err
	}
	defer c.Close()
	x, err := c.Exchange(cmdContext(cmd), name, id)
	if err != nil {
		return nil, true, inspectRefusal(err, name, id)
	}
	return &x.Exchange, true, nil
}

func inspectOne(cmd *cobra.Command, name string, id int64, o inspectOpts) error {
	ex, ok, err := fetchExchange(cmd, name, id)
	if !ok || err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	switch {
	case o.jsonOut:
		return emitJSON(ex)
	case o.curl:
		line, complete := inspect.Curl(*ex)
		fmt.Fprintln(w, line)
		if !complete {
			fmt.Fprintln(os.Stderr, tr("inspect.curlNoBody"))
		}
		return nil
	case o.body != "":
		b, h := ex.RequestBody, ex.RequestHeader
		if o.body == "resp" {
			b, h = ex.ResponseBody, ex.ResponseHeader
		}
		data := b.Data
		if !o.raw {
			data, _, _ = inspect.DecodeBody(b, h)
		}
		_, err := w.Write(data)
		if b.Truncated {
			fmt.Fprintln(os.Stderr, tr("inspect.truncated", "Kept", humanBytes(int64(len(b.Data))), "Size", humanBytes(b.Size)))
		}
		return err
	}
	printExchange(w, name, ex, o.raw, useColor(w))
	return nil
}

// printExchange is the detail view: what happened in two lines, then the
// request and the response.
func printExchange(w io.Writer, name string, ex *inspect.Exchange, raw, color bool) {
	target := ex.Method + " " + ex.Path
	if ex.Query != "" {
		target += "?" + ex.Query
	}
	status := statusText(ex.Summary(), color)
	if ex.Status != 0 && ex.Outcome.Done() {
		status += " " + http.StatusText(ex.Status)
	}
	fmt.Fprintf(w, "#%d  %s   %s\n", ex.ID, target, status)
	meta := []string{ex.Start.Local().Format("2006-01-02 15:04:05")}
	if ex.Outcome.Done() {
		meta = append(meta, humanDuration(ex.DurationMs))
	} else {
		meta = append(meta, tr("inspect.outcome.in_flight"))
	}
	if ex.Remote != "" {
		meta = append(meta, tr("inspect.from", "Addr", ex.Remote))
	}
	if ex.ReplayOf != 0 {
		meta = append(meta, tr("inspect.replayOf", "ID", ex.ReplayOf))
	}
	if ok, _ := ex.Replayable(); ok {
		meta = append(meta, fmt.Sprintf("qalum replay %s %d", name, ex.ID))
	}
	fmt.Fprintf(w, "    %s\n", strings.Join(meta, " · "))
	if ex.Outcome.Done() && ex.Outcome != inspect.OutcomeOK && ex.Outcome != inspect.OutcomeUpgraded {
		line := outcomeText(ex.Outcome)
		if ex.Error != "" {
			line += ": " + ex.Error
		}
		fmt.Fprintf(w, "    %s\n", line)
	}

	fmt.Fprintf(w, "\n▸ %s\n", tr("inspect.request"))
	printHeaders(w, ex.RequestHeader)
	if ex.WebSocket == nil {
		printBody(w, ex.RequestBody, ex.RequestHeader, raw, "req")
	}
	if ex.Status != 0 {
		fmt.Fprintf(w, "\n▸ %s\n", tr("inspect.response"))
		printHeaders(w, ex.ResponseHeader)
		if ex.WebSocket == nil {
			printBody(w, ex.ResponseBody, ex.ResponseHeader, raw, "resp")
		}
		if len(ex.SentHeader) > 0 {
			printRewrites(w, ex.ResponseHeader, ex.SentHeader)
		}
	}
	if ws := ex.WebSocket; ws != nil {
		printWebSocket(w, ws)
	}
}

func printHeaders(w io.Writer, h map[string][]string) {
	keys := make([]string, 0, len(h))
	width := 0
	for k := range h {
		keys = append(keys, k)
		if len(k) > width {
			width = len(k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range h[k] {
			fmt.Fprintf(w, "  %-*s  %s\n", width, k, v)
		}
	}
}

// printBody prints a body laid out for reading, its first detailBodyLines
// lines, and a note of what was done to it.
func printBody(w io.Writer, b inspect.Body, h map[string][]string, raw bool, which string) {
	if b.Size == 0 {
		return
	}
	data := b.Data
	var notes []string
	if !raw {
		var how inspect.Decoding
		var enc string
		data, how, enc = inspect.DecodeBody(b, h)
		switch how {
		case inspect.Decoded:
			notes = append(notes, tr("inspect.decompressed", "Enc", enc))
		case inspect.DecodeUnsupported:
			notes = append(notes, tr("inspect.compressedRaw", "Enc", enc))
			data = b.Data
		}
	}
	if b.Truncated {
		notes = append(notes, tr("inspect.truncated", "Kept", humanBytes(int64(len(b.Data))), "Size", humanBytes(b.Size)))
	}
	ct := http.Header(h).Get("Content-Type")
	text, kind := inspect.Pretty(data, ct)
	if raw && inspect.IsText(data) {
		text, kind = string(data), inspect.KindText
	}
	fmt.Fprintln(w)
	if kind == inspect.KindBinary {
		fmt.Fprintf(w, "  %s\n", tr("inspect.binary", "Size", humanBytes(b.Size), "Type", orNone(ct)))
	} else {
		// Bounded by lines and by characters: a minified JSON document or a
		// file upload is one line a megabyte long.
		lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		budget, cut := detailBodyChars, false
		for i, l := range lines {
			if i == detailBodyLines {
				cut = true
				break
			}
			r := []rune(l)
			if len(r) > budget {
				fmt.Fprintf(w, "  %s…\n", string(r[:budget]))
				cut = true
				break
			}
			budget -= len(r)
			fmt.Fprintf(w, "  %s\n", l)
		}
		if cut {
			fmt.Fprintf(w, "  %s\n", tr("inspect.moreBody", "Which", which))
		}
	}
	label := humanBytes(b.Size)
	if kind != inspect.KindBinary && kind != inspect.KindEmpty {
		label += " · " + strings.ToUpper(string(kind))
	}
	notes = append([]string{label}, notes...)
	fmt.Fprintf(w, "  %s\n", "("+strings.Join(notes, " · ")+")")
}

func orNone(s string) string {
	if s == "" {
		return "application/octet-stream"
	}
	return s
}

// printRewrites lists the response headers CD-003 changed on the way to the
// caller, so a redirect that went somewhere unexpected can be traced.
func printRewrites(w io.Writer, orig, sent map[string][]string) {
	fmt.Fprintf(w, "\n  %s\n", tr("inspect.rewritten"))
	keys := make([]string, 0, len(sent))
	for k := range sent {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		before, after := orig[k], sent[k]
		for i := range after {
			if i < len(before) && before[i] == after[i] {
				continue
			}
			was := ""
			if i < len(before) {
				was = before[i]
			}
			fmt.Fprintf(w, "    %s: %s → %s\n", k, was, after[i])
		}
	}
}

func printWebSocket(w io.Writer, ws *inspect.WebSocket) {
	fmt.Fprintf(w, "\n▸ %s\n", tr("inspect.websocket", "Count", ws.Total,
		"In", humanBytes(ws.BytesIn), "Out", humanBytes(ws.BytesOut)))
	if ws.Dropped > 0 {
		fmt.Fprintf(w, "  %s\n", tr("inspect.wsDropped", "Count", ws.Dropped))
	}
	for _, m := range ws.Messages {
		dir := "←"
		if m.FromClient {
			dir = "→"
		}
		text := ""
		switch {
		case m.Type == "text" && !m.StillCompressed:
			text = strings.ReplaceAll(string(m.Data.Data), "\n", "⏎")
		case m.Type == "close" && len(m.Data.Data) >= 2:
			text = fmt.Sprintf("%d %s", int(m.Data.Data[0])<<8|int(m.Data.Data[1]), m.Data.Data[2:])
		case m.Data.Size > 0:
			text = tr("inspect.binary", "Size", humanBytes(m.Data.Size), "Type", m.Type)
		}
		if m.Data.Truncated {
			text += " … " + tr("inspect.truncated", "Kept", humanBytes(int64(len(m.Data.Data))), "Size", humanBytes(m.Data.Size))
		}
		kind := m.Type
		if m.Compressed {
			kind += "·z"
		}
		fmt.Fprintf(w, "  %s %s %-8s %s\n", dir, m.At.Local().Format("15:04:05"), kind, middleTruncate(text, 200))
	}
	if ws.CloseCode != 0 {
		fmt.Fprintf(w, "  %s\n", tr("inspect.wsClosed", "Code", ws.CloseCode, "Reason", ws.CloseReason))
	}
	if ws.ParseError != "" {
		fmt.Fprintf(w, "  %s\n", tr("inspect.wsParseError", "Err", ws.ParseError))
	}
}

// --- replay ---

type replayOpts struct {
	yes, jsonOut  bool
	method, path  string
	headers       []string
	removeHeaders []string
	bodyFile      string
}

func newReplayCmd() *cobra.Command {
	var o replayOpts
	c := &cobra.Command{
		Use:   "replay <name> <id>",
		Short: "Send a recorded request to the application again",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 2 {
				return usageError("replay <name> <id>")
			}
			id, err := strconv.ParseInt(strings.TrimPrefix(args[1], "#"), 10, 64)
			if err != nil || id <= 0 {
				return usageError(tr("inspect.badID", "Value", quoted(args[1])))
			}
			return runReplay(cmd, args[0], id, o)
		},
	}
	f := c.Flags()
	f.BoolVarP(&o.yes, "yes", "y", false, "send a request that is not idempotent without asking")
	f.BoolVar(&o.jsonOut, "json", false, "emit JSON output")
	f.StringVar(&o.method, "method", "", "send with this method instead")
	f.StringVar(&o.path, "path", "", "send to this path (and query) instead")
	f.StringArrayVarP(&o.headers, "header", "H", nil, "set a header, \"Name: value\"; repeat for more")
	f.StringArrayVar(&o.removeHeaders, "remove-header", nil, "leave out this header; repeat for more")
	f.StringVar(&o.bodyFile, "body-file", "", "send this file as the body (- for standard input)")
	return c
}

var idempotentMethods = map[string]bool{"GET": true, "HEAD": true, "OPTIONS": true, "TRACE": true}

func runReplay(cmd *cobra.Command, name string, id int64, o replayOpts) error {
	mod := &daemon.ReplaySpec{Method: strings.ToUpper(strings.TrimSpace(o.method)), Path: o.path}
	for _, h := range o.headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok || strings.TrimSpace(k) == "" {
			return usageError(tr("replay.badHeader", "Value", quoted(h)))
		}
		if mod.Header == nil {
			mod.Header = map[string][]string{}
		}
		k = http.CanonicalHeaderKey(strings.TrimSpace(k))
		mod.Header[k] = append(mod.Header[k], strings.TrimSpace(v))
	}
	mod.RemoveHeader = o.removeHeaders
	if o.bodyFile != "" {
		var data []byte
		var err error
		if o.bodyFile == "-" {
			data, err = io.ReadAll(bufio.NewReader(cmd.InOrStdin()))
		} else {
			data, err = os.ReadFile(o.bodyFile)
		}
		if err != nil {
			return usageError(tr("replay.bodyFile", "File", o.bodyFile, "Err", err.Error()))
		}
		mod.Body, mod.BodySet = data, true
	}

	orig, ok, err := fetchExchange(cmd, name, id)
	if !ok || err != nil {
		return err
	}
	if replayable, why := orig.Replayable(); !replayable && !(why == "body_truncated" && mod.BodySet) {
		return exitErr{msg: notReplayable(why, id), code: exitcode.UsageConfigError}
	}
	method := orig.Method
	if mod.Method != "" {
		method = mod.Method
	}
	if !idempotentMethods[method] && !o.yes {
		size := orig.RequestBody.Size
		if mod.BodySet {
			size = int64(len(mod.Body))
		}
		path := orig.Path
		if orig.Query != "" {
			path += "?" + orig.Query
		}
		target := strings.TrimSuffix(orig.Target, "/") + orDefaultStr(mod.Path, path)
		s, _ := config.Load()
		if interactivityFor(cmd, s) != interactive.ModeEnabled || o.jsonOut {
			return &interactive.MissingInputFatalError{What: "--yes",
				Message: tr("replay.needsYes", "Method", method)}
		}
		question := tr("replay.confirm", "ID", id, "Method", method, "Target", target, "Size", humanBytes(size))
		if !prompterFor(cmd).Confirm(question) {
			return exitErr{msg: tr("replay.cancelled"), code: exitcode.Unspecified}
		}
	}

	c, ok, err := inspectConn(cmd)
	if !ok {
		return err
	}
	defer c.Close()
	ex, err := c.Replay(cmdContext(cmd), name, id, mod)
	if err != nil {
		var ae *daemon.APIError
		if errors.As(err, &ae) {
			switch ae.Code {
			case daemon.ErrorNotReplayable:
				return exitErr{msg: notReplayable(ae.Message, id), code: exitcode.UsageConfigError}
			case daemon.ErrorReplayFailed:
				if o.jsonOut && ae.Exchange != nil {
					_ = emitJSON(ae.Exchange)
				}
				return exitErr{msg: tr("replay.failed", "Err", ae.Message), code: exitcode.LocalPortNotListen}
			}
		}
		return inspectRefusal(err, name, id)
	}
	if o.jsonOut {
		return emitJSON(ex)
	}
	printReplayResult(cmd.OutOrStdout(), name, orig, &ex, useColor(cmd.OutOrStdout()))
	return nil
}

// notReplayable says why a recorded request cannot be sent as it was.
func notReplayable(why string, id int64) string {
	if why == "upgrade" {
		return tr("replay.notUpgrade", "ID", id)
	}
	return tr("replay.notTruncated", "ID", id)
}

// outcomeText names how an exchange ended, for one that has no status to
// show or ended badly.
func outcomeText(o inspect.Outcome) string {
	switch o {
	case inspect.OutcomeInFlight:
		return tr("inspect.outcome.in_flight")
	case inspect.OutcomeUpstreamError:
		return tr("inspect.outcome.upstream_error")
	case inspect.OutcomeUnavailable:
		return tr("inspect.outcome.unavailable")
	case inspect.OutcomeCancelled:
		return tr("inspect.outcome.cancelled")
	case inspect.OutcomeAborted:
		return tr("inspect.outcome.aborted")
	case inspect.OutcomeUpgraded:
		return tr("inspect.outcome.upgraded")
	}
	return string(o)
}

func orDefaultStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// printReplayResult puts the replay beside the request it re-sent.
func printReplayResult(w io.Writer, name string, orig, ex *inspect.Exchange, color bool) {
	target := ex.Method + " " + ex.Path
	if ex.Query != "" {
		target += "?" + ex.Query
	}
	fmt.Fprintf(w, "#%d ↻%d  %s → %s\n\n", ex.ID, orig.ID, target, ex.Target)
	firstLine := func(e *inspect.Exchange) string {
		data, _, _ := inspect.DecodeBody(e.ResponseBody, e.ResponseHeader)
		if !inspect.IsText(data) {
			if e.ResponseBody.Size == 0 {
				return "—"
			}
			return humanBytes(e.ResponseBody.Size)
		}
		line, _, _ := strings.Cut(strings.TrimSpace(string(data)), "\n")
		if line == "" {
			return "—"
		}
		return middleTruncate(line, 40)
	}
	rows := [][]string{
		{"", tr("replay.original", "ID", orig.ID), tr("replay.this", "ID", ex.ID)},
		{tr("table.status"), statusText(orig.Summary(), color), statusText(ex.Summary(), color)},
		{tr("table.duration"), humanDuration(orig.DurationMs), humanDuration(ex.DurationMs)},
		{tr("replay.body"), firstLine(orig), firstLine(ex)},
	}
	printColumns(w, rows)
	fmt.Fprintf(w, "\n%s\n", tr("replay.seeIt", "Command", fmt.Sprintf("qalum inspect %s %d", name, ex.ID)))
}

// --- web ---

func inspectWeb(cmd *cobra.Command, o inspectOpts) error {
	c, ok, err := inspectConn(cmd)
	if !ok {
		return err
	}
	defer c.Close()
	port := o.port
	if port == 0 {
		if s, err := config.Load(); err == nil && s != nil {
			port = s.InspectPort
		}
	}
	if port < 0 || port > 65535 {
		return usageError(tr("inspect.badPort", "Value", port))
	}
	ctx := cmdContext(cmd)
	open := func(port int) (daemon.WebInfo, error) {
		if o.revoke {
			return c.RevokeInspectorSessions(ctx)
		}
		return c.OpenInspector(ctx, port, displayLang())
	}
	web, err := open(port)
	var ae *daemon.APIError
	if errors.As(err, &ae) && ae.Code == daemon.ErrorPortInUse && ae.Web != nil {
		taken, free := ae.Web.Port, ae.Web.FreePort
		s, _ := config.Load()
		if free == 0 || o.jsonOut || interactivityFor(cmd, s) != interactive.ModeEnabled ||
			!prompterFor(cmd).Confirm(tr("inspect.web.portTaken", "Port", taken, "Free", free)) {
			msg := tr("inspect.web.portInUse", "Port", taken)
			if free != 0 {
				msg += "\n\n  " + tr("inspect.web.portHint", "Free", free)
			}
			return exitErr{msg: msg, code: exitcode.Unspecified}
		}
		web, err = open(free)
	}
	if err != nil {
		return inspectRefusal(err, "", 0)
	}
	if o.jsonOut {
		return emitJSON(web)
	}
	if o.revoke {
		fmt.Fprintln(os.Stderr, tr("inspect.web.revoked", "Count", web.Revoked))
		return nil
	}
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "%s\n  %s\n", tr("inspect.web.link", "Seconds", web.LoginTTLSeconds), web.Login)
	if o.noOpen {
		return nil
	}
	if err := interactive.OpenBrowser(web.Login); err != nil {
		fmt.Fprintln(os.Stderr, tr("inspect.web.noBrowser"))
		return nil
	}
	fmt.Fprintln(os.Stderr, tr("inspect.web.opened"))
	return nil
}
