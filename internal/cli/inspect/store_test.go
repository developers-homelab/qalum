package inspect

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func newOn(l Limits) *Store {
	s := NewStore(l)
	s.SetEnabled(true)
	return s
}

func recordOne(s *Store, path string, resp []byte) int64 {
	c := s.Begin(Request{Method: "GET", Path: path})
	c.Response(200, map[string][]string{"Content-Type": {"text/plain"}}, nil)
	c.ResponseData(resp)
	c.Finish(OutcomeOK, "")
	return c.ID()
}

func TestAStoreThatIsOffRecordsNothing(t *testing.T) {
	s := NewStore(DefaultLimits)
	if c := s.Begin(Request{Method: "GET", Path: "/"}); c != nil {
		t.Fatal("Begin on a store that is off returned a capture")
	}
	// Every Capture method takes a nil receiver: the forwarder never asks.
	var c *Capture
	c.Response(200, nil, nil)
	c.ResponseData([]byte("x"))
	c.Finish(OutcomeOK, "")
	if r := c.TeeRequest(strings.NewReader("body")); r == nil {
		t.Fatal("TeeRequest on a nil capture lost the reader")
	}
	if n := len(s.List()); n != 0 {
		t.Fatalf("store holds %d exchanges", n)
	}
	var nilStore *Store
	if nilStore.Begin(Request{}) != nil || nilStore.Enabled() {
		t.Fatal("a nil store records")
	}
}

func TestTheOldestExchangeGoesFirstWhenTheCountIsReached(t *testing.T) {
	s := newOn(Limits{MaxEntries: 3, MaxBytes: 1 << 20, BodyLimit: 1 << 10})
	for i := 0; i < 5; i++ {
		recordOne(s, "/"+string(rune('a'+i)), nil)
	}
	got := s.Summaries()
	if len(got) != 3 || got[0].ID != 3 || got[2].ID != 5 {
		t.Fatalf("kept %+v, want ids 3..5", got)
	}
	if _, err := s.Get(1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(1) = %v, want ErrNotFound", err)
	}
}

func TestTheByteBudgetDropsOldExchangesButNeverTheNewest(t *testing.T) {
	s := newOn(Limits{MaxEntries: 100, MaxBytes: 4096, BodyLimit: 4096})
	big := bytes.Repeat([]byte("x"), 1500)
	for i := 0; i < 4; i++ {
		recordOne(s, "/", big)
	}
	st := s.Stats()
	if st.Bytes > st.Limits.MaxBytes {
		t.Fatalf("store holds %d bytes over a %d budget", st.Bytes, st.Limits.MaxBytes)
	}
	if st.Entries >= 4 || st.Entries == 0 {
		t.Fatalf("store holds %d exchanges, want fewer than 4 and at least 1", st.Entries)
	}
	list := s.List()
	if list[len(list)-1].ID != 4 {
		t.Fatalf("newest kept is #%d, want #4", list[len(list)-1].ID)
	}
	// One exchange larger than the whole budget still stays: it is the one
	// about to be looked at.
	recordOne(s, "/huge", bytes.Repeat([]byte("y"), 4096))
	if l := s.List(); len(l) != 1 || l[0].Path != "/huge" {
		t.Fatalf("after an oversized exchange the store holds %d, want just it", len(l))
	}
}

func TestABodyPastTheLimitIsCutOffAndMeasured(t *testing.T) {
	s := newOn(Limits{MaxEntries: 10, MaxBytes: 1 << 20, BodyLimit: 10})
	c := s.Begin(Request{Method: "POST", Path: "/up"})
	r := c.TeeRequest(strings.NewReader(strings.Repeat("a", 25)))
	got, _ := io.ReadAll(r)
	if len(got) != 25 {
		t.Fatalf("the tee changed what the application reads: %d bytes", len(got))
	}
	c.Response(200, nil, nil)
	c.ResponseData([]byte("0123456"))
	c.ResponseData([]byte("789abc"))
	c.Finish(OutcomeOK, "")
	ex, _ := s.Get(c.ID())
	if ex.RequestBody.Size != 25 || len(ex.RequestBody.Data) != 10 || !ex.RequestBody.Truncated {
		t.Fatalf("request body = size %d kept %d truncated %v", ex.RequestBody.Size, len(ex.RequestBody.Data), ex.RequestBody.Truncated)
	}
	if ex.ResponseBody.Size != 13 || string(ex.ResponseBody.Data) != "0123456789" || !ex.ResponseBody.Truncated {
		t.Fatalf("response body = %+v", ex.ResponseBody)
	}
	if ok, why := ex.Replayable(); ok || why != "body_truncated" {
		t.Fatalf("Replayable = %v %q, want false body_truncated", ok, why)
	}
}

func TestARequestBodyThatBreaksOffMarksTheExchangeAborted(t *testing.T) {
	s := newOn(DefaultLimits)
	c := s.Begin(Request{Method: "POST", Path: "/"})
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("part"))
		_ = pw.CloseWithError(io.ErrUnexpectedEOF)
	}()
	_, _ = io.ReadAll(c.TeeRequest(pr))
	c.Response(200, nil, nil)
	c.Finish(OutcomeOK, "")
	ex, _ := s.Get(c.ID())
	if ex.Outcome != OutcomeAborted {
		t.Fatalf("outcome = %s, want aborted", ex.Outcome)
	}
}

func TestClearKeepsNumberingGoing(t *testing.T) {
	s := newOn(DefaultLimits)
	recordOne(s, "/a", nil)
	recordOne(s, "/b", nil)
	s.Clear()
	if len(s.List()) != 0 {
		t.Fatal("clear left exchanges behind")
	}
	if id := recordOne(s, "/c", nil); id != 3 {
		t.Fatalf("first id after clear = %d, want 3: an id once shown must not come to mean another request", id)
	}
}

func TestFollowersHearBeginAndEnd(t *testing.T) {
	s := newOn(DefaultLimits)
	events, cancel := s.Subscribe()
	defer cancel()
	c := s.Begin(Request{Method: "GET", Path: "/stream"})
	if e := <-events; e.Kind != EventBegin || e.Summary.Outcome != OutcomeInFlight {
		t.Fatalf("first event = %+v, want begin in_flight", e)
	}
	c.Finish(OutcomeCancelled, "caller left")
	if e := <-events; e.Kind != EventEnd || e.Summary.Outcome != OutcomeCancelled {
		t.Fatalf("second event = %+v, want end cancelled", e)
	}
}

func TestSentHeaderIsKeptOnlyWhenTheRewriteChangedSomething(t *testing.T) {
	s := newOn(DefaultLimits)
	h := map[string][]string{"Location": {"http://127.0.0.1:3000/x"}, "Set-Cookie": {"a=1", "b=2"}}
	c := s.Begin(Request{Method: "GET", Path: "/"})
	c.Response(302, h, h)
	c.Finish(OutcomeOK, "")
	ex, _ := s.Get(c.ID())
	if ex.SentHeader != nil {
		t.Fatal("an unchanged header block was stored twice")
	}
	sent := map[string][]string{"Location": {"/x"}, "Set-Cookie": {"a=1", "b=2"}}
	c = s.Begin(Request{Method: "GET", Path: "/"})
	c.Response(302, h, sent)
	c.Finish(OutcomeOK, "")
	ex, _ = s.Get(c.ID())
	if got := ex.SentHeader["Location"]; len(got) != 1 || got[0] != "/x" {
		t.Fatalf("sent Location = %v", got)
	}
	if got := ex.ResponseHeader["Set-Cookie"]; len(got) != 2 {
		t.Fatalf("every Set-Cookie value is kept: got %v", got)
	}
}

func TestReplaysAreRecordedEvenWhenRecordingIsOff(t *testing.T) {
	s := newOn(DefaultLimits)
	id := recordOne(s, "/", nil)
	s.SetEnabled(false)
	c := s.Begin(Request{Method: "GET", Path: "/", ReplayOf: id})
	if c == nil {
		t.Fatal("a replay the user asked for went unrecorded")
	}
}

func TestBodiesRoundTripThroughJSON(t *testing.T) {
	for _, data := range [][]byte{[]byte(`{"a":1}`), {0xff, 0x00, 0x10}} {
		b := Body{Data: data, Size: int64(len(data))}
		j, err := b.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		var back Body
		if err := back.UnmarshalJSON(j); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(back.Data, data) {
			t.Fatalf("round trip of %v gave %v (json %s)", data, back.Data, j)
		}
	}
}
