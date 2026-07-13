package main

import (
	"encoding/json"
	"io"
)

// writeJSON encodes v as indented JSON to out. Used by commands that support
// `--json` so human-oriented tabwriter formatting can be bypassed cleanly in
// scripts and CI pipelines.
func writeJSON(out io.Writer, v any) int {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return exitError
	}
	return exitOK
}
