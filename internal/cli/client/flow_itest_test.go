//go:build integration

package client

import (
	"bytes"
	"crypto/sha256"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"
)

// flow_itest_test.go covers per-stream flow control (CD-125, LIM-003) through
// a real server data plane and a real client speaking protocol 3.

// readSlowly reads r to EOF a chunk at a time with a pause before each read,
// into w, and returns how much it read.
func readSlowly(w io.Writer, r io.Reader, chunk int, pause time.Duration) (int64, error) {
	buf := make([]byte, chunk)
	var total int64
	for {
		time.Sleep(pause)
		n, err := r.Read(buf)
		total += int64(n)
		_, _ = w.Write(buf[:n])
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

func TestACallerSlowerThanTheTunnelGetsTheWholeResponse(t *testing.T) {
	// Found during staging load verification: the server queued what the client sent faster than
	// the caller read it, and ended the response once it was 8 MiB behind --
	// a 32 MiB download read at 4 MB/s stopped at 13.8 MB. The caller here is
	// far slower than the in-process tunnel; with the window the client waits
	// for it instead of being cut off.
	const size = 16 << 20
	body := make([]byte, size)
	rand.New(rand.NewSource(1)).Read(body)
	want := sha256.Sum256(body)
	base := tunnelTestbed(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(size))
		_, _ = w.Write(body)
	}))

	req, _ := http.NewRequest(http.MethodGet, base+"/big", nil)
	req.Host = "demo.tunnel.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	h := sha256.New()
	n, err := readSlowly(h, resp.Body, 64<<10, 3*time.Millisecond) // ~20 MB/s
	if err != nil || n != size {
		t.Fatalf("read %d of %d bytes: %v -- the response was cut off", n, size, err)
	}
	if !bytes.Equal(h.Sum(nil), want[:]) {
		t.Fatal("the bytes that arrived are not the bytes sent")
	}
}

func TestASlowUploadHoldsUpOnlyItsOwnRequest(t *testing.T) {
	// The other direction. The client used to write each request-body frame
	// into the application on the channel's read loop, so an application slow
	// to read one upload stalled every request behind it on the tunnel.
	const size = 1 << 20
	slowStarted := make(chan struct{})
	var once sync.Once
	base := tunnelTestbed(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			once.Do(func() { close(slowStarted) })
			// Takes nothing for a while: the old read loop sat in the first
			// write into this pipe for all of it.
			time.Sleep(2500 * time.Millisecond)
			n, _ := readSlowly(io.Discard, r.Body, 32<<10, time.Millisecond)
			_, _ = io.WriteString(w, strconv.FormatInt(n, 10))
			return
		}
		_, _ = io.WriteString(w, "fast")
	}))

	slowDone := make(chan string, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, base+"/slow", bytes.NewReader(make([]byte, size)))
		req.Host = "demo.tunnel.example.com"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			slowDone <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		slowDone <- string(b)
	}()
	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the slow upload never reached the application")
	}
	time.Sleep(200 * time.Millisecond) // the upload is well under way

	start := time.Now()
	req, _ := http.NewRequest(http.MethodGet, base+"/fast", nil)
	req.Host = "demo.tunnel.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /fast: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if took := time.Since(start); string(b) != "fast" || took > time.Second {
		t.Fatalf("/fast = %q after %v: the slow upload held up another request", b, took)
	}
	select {
	case got := <-slowDone:
		if got != strconv.Itoa(size) {
			t.Fatalf("the slow upload ended with %q, want all %d bytes", got, size)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the slow upload never finished")
	}
}
