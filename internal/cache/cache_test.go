package cache

import (
	"context"
	"strings"
	"testing"
)

func TestANonRedisURLIsRefusedWithoutItsPassword(t *testing.T) {
	_, err := Open(context.Background(), "http://qalum:hunter2@cache.example.com/")
	if err == nil {
		t.Fatal("Open accepted an http:// URL")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v, echoes the password", err)
	}
}

func TestTheRedisVersionIsReadFromInfo(t *testing.T) {
	for info, want := range map[string][3]int{
		"# Server\r\nredis_version:7.2.4\r\nredis_mode:standalone\r\n": {7, 2, 4},
		"redis_version:6.2.0\n":     {6, 2, 0},
		"redis_version:8.0.0-rc1\n": {8, 0, 0},
	} {
		got, ok := ParseRedisVersion(info)
		if !ok || got != want {
			t.Errorf("ParseRedisVersion(%q) = %v, %v; want %v", info, got, ok, want)
		}
	}
	if _, ok := ParseRedisVersion("# Server\r\nos:Linux\r\n"); ok {
		t.Error("a reply with no version parsed")
	}
}
