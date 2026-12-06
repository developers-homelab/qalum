//go:build integration

package cache

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
)

func TestACacheThatDoesNotAnswerIsAnErrorThatHidesThePassword(t *testing.T) {
	// A port nothing listens on: bind one, note it, close it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	_, err = Open(context.Background(), "redis://qalum:hunter2@"+addr+"/0")
	if err == nil {
		t.Fatal("Open succeeded against an address nothing listens on")
	}
	if !strings.Contains(err.Error(), "cache.url") {
		t.Errorf("err = %v, want it to name cache.url", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v, echoes the password", err)
	}
}

func TestARealCacheOpens(t *testing.T) {
	url := os.Getenv("QALUM_TEST_REDIS_URL")
	if url == "" {
		t.Skip("QALUM_TEST_REDIS_URL is not set")
	}
	c, err := Open(context.Background(), url)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = c.Close()
}
