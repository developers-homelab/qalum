package console

import (
	"testing"
	"time"
)

func TestTheDeduplicationWindowExpires(t *testing.T) {
	// Coming back to a screen after a break is a new event, not a repeat of
	// the last one.
	log := newForeignReadLog(time.Minute)
	now := time.Now()
	if !log.shouldRecord("a", "b", "detail", now) {
		t.Fatal("the first read was not recorded")
	}
	if log.shouldRecord("a", "b", "detail", now.Add(30*time.Second)) {
		t.Error("a read inside the window was recorded again")
	}
	if !log.shouldRecord("a", "b", "detail", now.Add(2*time.Minute)) {
		t.Error("a read past the window was not recorded")
	}
	// A different subject is a different event, whatever the timing.
	if !log.shouldRecord("a", "c", "detail", now.Add(2*time.Minute)) {
		t.Error("a read of another subject was collapsed into the first")
	}
}
