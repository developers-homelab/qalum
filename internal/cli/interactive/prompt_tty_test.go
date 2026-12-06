package interactive

import (
	"strings"
	"testing"
)

func TestAPrompterOverPipesStaysOnLines(t *testing.T) {
	// A pipe is not a terminal: the answers are read as lines, never as keys.
	if p := NewPrompter(strings.NewReader("x\n"), &strings.Builder{}); p.term != nil {
		t.Fatal("a Prompter over a pipe took the terminal path")
	}
}

func TestAMultiLineQuestionKeepsTheGuideBar(t *testing.T) {
	if got := message("first line\nsecond line:"); got != "first line\n│  second line" {
		t.Errorf("message = %q", got)
	}
}
