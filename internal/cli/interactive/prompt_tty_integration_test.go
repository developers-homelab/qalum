//go:build integration

package interactive

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yarlson/tap"
)

// These drive the terminal prompts through tap's mock reader and writer: keys
// in, frames out. They pin what this package decides -- what a cancel means,
// what the question says, where the frames go -- not how tap draws.

func mockTerm() (*ttyIO, *tap.MockReadable, *tap.MockWritable) {
	in, out := tap.NewMockReadable(), tap.NewMockWritable()
	return &ttyIO{in: in, out: out}, in, out
}

func frames(out *tap.MockWritable) string { return strings.Join(out.Buffer, "") }

// keys sends key presses once the prompt has started listening.
func keys(in *tap.MockReadable, send func()) {
	go func() {
		time.Sleep(50 * time.Millisecond)
		send()
	}()
}

func press(in *tap.MockReadable, names ...string) {
	for _, n := range names {
		in.SendKey("", tap.Key{Name: n})
	}
}

func typeText(in *tap.MockReadable, s string) {
	for _, r := range s {
		in.SendKey(string(r), tap.Key{Name: string(r), Rune: r})
	}
}

func TestChooseTakesTheOptionTheArrowKeysLandOn(t *testing.T) {
	term, in, out := mockTerm()
	keys(in, func() { press(in, "down", "return") })
	got, err := term.choose("伺服器 [1-2]：", []string{"home", "work"})
	if err != nil || got != "work" {
		t.Fatalf("choose = %q, %v; want work, nil", got, err)
	}
	f := frames(out)
	if !strings.Contains(f, "伺服器") || strings.Contains(f, "[1-2]") || strings.Contains(f, "：") {
		t.Errorf("the question should be asked without its number hint and colon:\n%s", f)
	}
}

func TestChooseCancelledIsNoAnswer(t *testing.T) {
	term, in, _ := mockTerm()
	keys(in, func() { press(in, "escape") })
	if _, err := term.choose("pick:", []string{"a", "b"}); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("err = %v, want ErrNoAnswer", err)
	}
}

func TestConfirmStartsOnNoAndCancelIsNo(t *testing.T) {
	term, in, _ := mockTerm()
	keys(in, func() { press(in, "return") })
	if term.confirm("remove it?") {
		t.Error("Enter on the default consented; the default is No (CD-032)")
	}
	term, in, _ = mockTerm()
	keys(in, func() { press(in, "escape") })
	if term.confirm("remove it?") {
		t.Error("a cancelled confirmation consented")
	}
}

func TestConfirmConsentsOnlyWhenYesIsChosen(t *testing.T) {
	term, in, _ := mockTerm()
	keys(in, func() { press(in, "left", "return") })
	if !term.confirm("remove it?") {
		t.Error("toggling to Yes and pressing Enter did not consent")
	}
}

func TestTextRefusesEmptyThenTakesTheAnswer(t *testing.T) {
	term, in, out := mockTerm()
	keys(in, func() { press(in, "return"); typeText(in, "work"); press(in, "return") })
	got, err := term.text(context.Background(), "name:", "", func(string) error { return nil })
	if err != nil || got != "work" {
		t.Fatalf("text = %q, %v; want work, nil", got, err)
	}
	if !strings.Contains(frames(out), "Required") && !strings.Contains(frames(out), "必填") {
		t.Errorf("an empty Enter should say the answer is required:\n%s", frames(out))
	}
}

func TestTextShowsWhyAnAnswerWasRefused(t *testing.T) {
	term, in, out := mockTerm()
	keys(in, func() {
		typeText(in, "abc")
		press(in, "return", "backspace", "backspace", "backspace")
		typeText(in, "80")
		press(in, "return")
	})
	got, err := term.text(context.Background(), "port:", "", acceptDigits)
	if err != nil || got != "80" {
		t.Fatalf("text = %q, %v; want 80, nil", got, err)
	}
	if !strings.Contains(frames(out), "not a number: abc") {
		t.Errorf("the refusal was not shown:\n%s", frames(out))
	}
}

func TestTextCancelledIsNoAnswer(t *testing.T) {
	term, in, _ := mockTerm()
	keys(in, func() { typeText(in, "ab"); press(in, "escape") })
	if _, err := term.text(context.Background(), "name:", "", func(string) error { return nil }); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("err = %v, want ErrNoAnswer", err)
	}
}

func TestPasswordIsMaskedAndCancelIsNoAnswer(t *testing.T) {
	term, in, out := mockTerm()
	keys(in, func() { typeText(in, "s3cret"); press(in, "return") })
	got, err := term.password("password:")
	if err != nil || got != "s3cret" {
		t.Fatalf("password = %q, %v; want s3cret, nil", got, err)
	}
	if strings.Contains(frames(out), "s3cret") {
		t.Errorf("the secret was drawn:\n%s", frames(out))
	}
	term, in, _ = mockTerm()
	keys(in, func() { press(in, "escape") })
	if _, err := term.password("password:"); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("cancelled: err = %v, want ErrNoAnswer", err)
	}
}

func TestTextWithADefaultTakesItOnEnterAndOnCancel(t *testing.T) {
	term, in, _ := mockTerm()
	keys(in, func() { press(in, "return") })
	got, err := term.text(context.Background(), "name:", "https://a.example", func(string) error { return nil })
	if err != nil || got != "https://a.example" {
		t.Fatalf("Enter on nothing = %q, %v; want the default", got, err)
	}
	term, in, _ = mockTerm()
	keys(in, func() { press(in, "escape") })
	got, err = term.text(context.Background(), "name:", "https://a.example", func(string) error { return nil })
	if err != nil || got != "https://a.example" {
		t.Fatalf("cancel = %q, %v; want the default", got, err)
	}
}

func TestTextEndsWhenItsContextDoes(t *testing.T) {
	term, _, _ := mockTerm()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	done := make(chan error, 1)
	go func() {
		_, err := term.text(ctx, "code:", "", func(string) error { return nil })
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNoAnswer) {
			t.Fatalf("err = %v, want ErrNoAnswer", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the prompt kept waiting after its context ended")
	}
}
