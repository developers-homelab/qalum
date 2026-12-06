package interactive

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func acceptDigits(a string) error {
	for _, r := range a {
		if r < '0' || r > '9' {
			return errors.New("not a number: " + a)
		}
	}
	return nil
}

func TestAskSkipsBlankLinesAndRepeatsAfterARejectedAnswer(t *testing.T) {
	var out bytes.Buffer
	p := NewPrompter(strings.NewReader("\nabc\n3000\n"), &out)
	got, err := p.Ask("port:", acceptDigits)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if got != "3000" {
		t.Fatalf("answer = %q, want 3000", got)
	}
	if strings.Count(out.String(), "port:") != 3 {
		t.Errorf("question asked %d times, want 3:\n%s", strings.Count(out.String(), "port:"), out.String())
	}
	if !strings.Contains(out.String(), "not a number: abc") {
		t.Errorf("the rejected answer was not explained:\n%s", out.String())
	}
}

func TestAskTakesALastLineWithNoNewline(t *testing.T) {
	// A pipe's last answer often has no trailing newline; it is still an
	// answer.
	p := NewPrompter(strings.NewReader("8080"), &bytes.Buffer{})
	got, err := p.Ask("port:", acceptDigits)
	if err != nil || got != "8080" {
		t.Fatalf("Ask = %q, %v; want 8080, nil", got, err)
	}
}

func TestAskAtTheEndOfInputIsNoAnswer(t *testing.T) {
	for _, in := range []string{"", "\n\n", "abc"} {
		p := NewPrompter(strings.NewReader(in), &bytes.Buffer{})
		if _, err := p.Ask("port:", acceptDigits); !errors.Is(err, ErrNoAnswer) {
			t.Errorf("input %q: err = %v, want ErrNoAnswer", in, err)
		}
	}
}

func TestConfirmConsentsOnlyToYes(t *testing.T) {
	cases := map[string]bool{
		"y\n":     true,
		"YES\n":   true,
		" yes \n": true,
		"\n":      false, // the default is no
		"n\n":     false,
		"sure\n":  false,
		"":        false, // no answer is not consent (CD-032)
	}
	for in, want := range cases {
		var out bytes.Buffer
		if got := NewPrompter(strings.NewReader(in), &out).Confirm("remove it?"); got != want {
			t.Errorf("Confirm(%q) = %v, want %v", in, got, want)
		}
		if !strings.Contains(out.String(), "remove it? [y/N]") {
			t.Errorf("Confirm(%q) printed %q; want the question with its default", in, out.String())
		}
	}
}

func TestChooseTakesANumberOrANameAndAsksAgainOtherwise(t *testing.T) {
	options := []string{"api", "web"}
	for in, want := range map[string]string{
		"2\n":         "web",
		"api\n":       "api",
		"0\n3\nweb\n": "web", // out of range either side
		"nope\n1\n":   "api",
	} {
		var out bytes.Buffer
		got, err := NewPrompter(strings.NewReader(in), &out).Choose("pick [1-2]:", options)
		if err != nil || got != want {
			t.Errorf("Choose(%q) = %q, %v; want %q", in, got, err, want)
		}
		if !strings.Contains(out.String(), "  1) api\n  2) web\n") {
			t.Errorf("Choose(%q) did not list the options:\n%s", in, out.String())
		}
	}
	if _, err := NewPrompter(strings.NewReader("9\n"), &bytes.Buffer{}).Choose("pick:", options); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("no acceptable answer: err = %v, want ErrNoAnswer", err)
	}
}

func TestPromptersSharingAnInputLeaveEachOthersAnswers(t *testing.T) {
	// A command asks each question through a Prompter of its own, over the
	// one stdin. Piped answers arrive all at once; a Prompter that buffered
	// would take the second answer into the first question and lose it.
	in := strings.NewReader("1\n2\n")
	first, _ := NewPrompter(in, &bytes.Buffer{}).Ask("a:", acceptDigits)
	second, err := NewPrompter(in, &bytes.Buffer{}).Ask("b:", acceptDigits)
	if first != "1" || second != "2" || err != nil {
		t.Fatalf("answers = %q, %q (%v); want 1, 2", first, second, err)
	}
}
