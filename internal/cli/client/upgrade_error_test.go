//go:build integration

package client

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestARefusedUpgradeSaysWhyByStatus(t *testing.T) {
	// The WebSocket library reports a refused upgrade only as text. The
	// statuses the server uses for "not yet" are named here, so the daemon
	// decides by sentinel (ID-081).
	for status, want := range map[int]error{
		http.StatusServiceUnavailable: ErrServerUnavailable,
		http.StatusConflict:           ErrChallengeStale,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"error":"x"}`, status)
		}))
		err := DialAndRun(context.Background(), ConnectOptions{
			ServerURL: srv.URL, Token: "pthk_test",
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		srv.Close()
		if !errors.Is(err, want) {
			t.Errorf("upgrade answered %d: err = %v, want %v", status, err, want)
		}
	}
}

func TestAnUpgradeRefusedForAnotherReasonIsLeftAsItWas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	err := DialAndRun(context.Background(), ConnectOptions{
		ServerURL: srv.URL, Token: "pthk_test",
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if errors.Is(err, ErrServerUnavailable) || errors.Is(err, ErrChallengeStale) || err == nil {
		t.Fatalf("err = %v, want the plain 401 failure", err)
	}
}
