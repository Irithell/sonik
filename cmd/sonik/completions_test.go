package main

import (
	"bytes"
	"strings"
	"testing"

	serrors "github.com/Irithell/sonik/internal/errors"
)

func TestRunCompletions(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		var out bytes.Buffer
		if err := runCompletions([]string{shell}, &out); err != nil {
			t.Fatalf("%s: %v", shell, err)
		}
		script := out.String()
		if strings.Contains(script, "%!") {
			t.Fatalf("%s: bad format verb in script:\n%s", shell, script)
		}
		for _, cmd := range completionCommands {
			if !strings.Contains(script, cmd) {
				t.Fatalf("%s: script does not offer %q", shell, cmd)
			}
		}
	}
	for _, args := range [][]string{nil, {"tcsh"}, {"bash", "zsh"}} {
		if err := runCompletions(args, &bytes.Buffer{}); serrors.ExtractCode(err) != serrors.CodeInvalidRequest {
			t.Fatalf("args %v: expected %s, got %v", args, serrors.CodeInvalidRequest, err)
		}
	}
}
