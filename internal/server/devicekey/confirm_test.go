//go:build integration

package devicekey

import (
	"context"
	"net/http"
	"testing"
)

type askEveryone struct{}

func (askEveryone) DeviceLoginConfirmation(context.Context, string) (bool, error) { return true, nil }

func TestALoginApprovedWithACodeFinishesOnlyWhenTheCodeIsTyped(t *testing.T) {
	// AUTH-026 over HTTP, as the CLI sees it: the poll says the approval is
	// waiting for a code, a wrong code says how many tries are left, and the
	// right one answers like an approved poll.
	h := newHarness(t)
	h.svc.Confirmation = askEveryone{}
	_, encoded := testPublicKey(t)
	_, reg := h.post(t, PathRegister, `{"public_key":"`+encoded+`"}`)
	handle, _ := reg["handle"].(string)

	approval, err := h.svc.Approve(context.Background(), handle, "p1")
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}

	_, body := h.post(t, PathPoll, `{"handle":"`+handle+`"}`)
	if body["status"] != "awaiting_confirmation" || body["key_id"] != nil {
		t.Fatalf("poll = %v, want awaiting_confirmation and no key", body)
	}
	if body["poll_interval_seconds"] == nil {
		t.Error("an awaiting poll did not repeat the interval")
	}

	resp, body := h.post(t, PathConfirm, `{"handle":"`+handle+`","code":"0000-0000"}`)
	if resp.StatusCode != http.StatusBadRequest || body["attempts_left"] != float64(4) {
		t.Fatalf("wrong code: %d %v, want 400 with attempts_left 4", resp.StatusCode, body)
	}

	resp, body = h.post(t, PathConfirm, `{"handle":"`+handle+`","code":"`+approval.ConfirmationCode+`"}`)
	if resp.StatusCode != http.StatusOK || body["status"] != "approved" || body["key_id"] == nil {
		t.Fatalf("right code: %d %v, want 200 approved with a key id", resp.StatusCode, body)
	}
	_, polled := h.post(t, PathPoll, `{"handle":"`+handle+`"}`)
	if polled["status"] != "approved" || polled["key_id"] != body["key_id"] {
		t.Errorf("poll after confirm = %v, want approved naming %v", polled, body["key_id"])
	}
}

func TestACodeForALoginNobodyApprovedIsAConflict(t *testing.T) {
	h := newHarness(t)
	_, encoded := testPublicKey(t)
	_, reg := h.post(t, PathRegister, `{"public_key":"`+encoded+`"}`)
	handle, _ := reg["handle"].(string)
	resp, _ := h.post(t, PathConfirm, `{"handle":"`+handle+`","code":"ABCD-EFGH"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", resp.StatusCode)
	}
	resp, _ = h.post(t, PathConfirm, `{"handle":"never-issued","code":"ABCD-EFGH"}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown handle: status = %d, want 404", resp.StatusCode)
	}
}
