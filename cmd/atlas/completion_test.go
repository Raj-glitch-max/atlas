package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCompletionSupportedShells(t *testing.T) {
	for _, tc := range []struct {
		shell string
		want  string
	}{
		{"bash", "_atlas_completions"},
		{"zsh", "#compdef atlas"},
		{"fish", "complete -c atlas"},
		{"powershell", "Register-ArgumentCompleter"},
		{"pwsh", "Register-ArgumentCompleter"},
	} {
		var out bytes.Buffer
		if code := run([]string{"completion", tc.shell}, &out); code != exitOK {
			t.Fatalf("completion %s exit=%d out=%s", tc.shell, code, out.String())
		}
		if !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "stats") {
			t.Fatalf("completion %s missing expected tokens:\n%s", tc.shell, out.String())
		}
	}
}

func TestCompletionUsageErrors(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"completion"}, &out); code != exitUsage {
		t.Fatalf("missing shell should exit %d, got %d", exitUsage, code)
	}
	out.Reset()
	if code := run([]string{"completion", "tcsh"}, &out); code != exitUsage {
		t.Fatalf("unsupported shell should exit %d, got %d", exitUsage, code)
	}
}
