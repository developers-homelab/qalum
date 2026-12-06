package interactive

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// browser.go opens a URL in the user's browser.
//
// Opening is a convenience on top of printing, never a substitute for it
// (AUTH-012): the URL goes to the terminal either way, because the machine
// running `login` is frequently not the machine the person is sitting at.

// OpenBrowser opens url with the platform's handler.
//
// It returns an error rather than swallowing one, so the caller can say
// "could not open a browser here" next to the URL it already printed. A
// machine with no display is the ordinary case for this product, not a fault.
func OpenBrowser(url string) error {
	if strings.TrimSpace(url) == "" {
		return fmt.Errorf("interactive: empty URL")
	}
	// Only http(s). The handler is given a string that came from a server
	// response, and platform openers will happily launch other schemes --
	// `file:` among them.
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("interactive: refusing to open a %s URL", schemeOf(url))
	}
	// A headless session has nothing to open. Saying so is more useful than a
	// platform error about a missing binary.
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return fmt.Errorf("interactive: no display; open the URL yourself")
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// `start` is a shell builtin, and the empty first argument is the
		// window title -- without it a quoted URL becomes the title and
		// nothing opens.
		cmd = exec.Command("cmd", "/c", "start", "", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("interactive: open browser: %w", err)
	}
	// Released rather than waited on: the opener may be a long-lived browser
	// process, and blocking here would hold up the polling loop that is the
	// whole point of the flow.
	return cmd.Process.Release()
}

func schemeOf(url string) string {
	if i := strings.Index(url, ":"); i > 0 {
		return url[:i]
	}
	return "relative"
}
