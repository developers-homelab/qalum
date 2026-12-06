package main

import (
	"bytes"
	"testing"
)

func TestDisplayWidthCountsWideCharactersAsTwoColumns(t *testing.T) {
	for s, want := range map[string]int{"api": 3, "連線": 4, "公開アドレス": 12, "（孤兒）": 8, "": 0} {
		if got := displayWidth(s); got != want {
			t.Errorf("displayWidth(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestWriteTableAlignsColumnsByDisplayWidth(t *testing.T) {
	var b bytes.Buffer
	writeTable(&b, [][]string{
		{"連線", "通道", "狀態", "公開網址"},
		{"api", "shop-api", "已連線", "https://shop-api.example.com"},
		{"web", "shop-web", "已關閉", ""},
	})
	want := "" +
		"連線   通道       狀態     公開網址\n" +
		"api    shop-api   已連線   https://shop-api.example.com\n" +
		"web    shop-web   已關閉\n"
	if b.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", b.String(), want)
	}
}
