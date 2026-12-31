// Package external provides actions for calling code outside the Flow
// process: exec (shell) and http.request (HTTP client). This is the polyglot escape hatch —
// any repository can expose a Bundle that wraps its own logic through
// one of these.
//
// Typical use:
//
//	external.exec(cmd: "python3 enhancer.py", input: .payload)
//	http.request(url: "https://api.example/v1/items", method: "GET")
package external

import (
	"embed"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "external"

//go:embed nflows
var fixturesFS embed.FS

func Bundle(_ map[string]string) compiler.Bundle {
	runtimeBundle := RuntimeBundle(nil)
	return compiler.Bundle{
		ID:         runtimeBundle.ID,
		Libraries:  runtimeBundle.Libraries,
		Fixtures:   fixturesFS,
		ArgSchemas: runtimeBundle.ArgSchemas,
	}
}

// RuntimeBundle keeps both external actions and their secret argument schemas
// available without embedding Flow fixtures or compile-time registrations.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	return compiler.RuntimeBundle{
		ID:        ID,
		Libraries: []action.Library{Library()},
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"http.request": {
				{Name: "url", Kind: compiler.ArgString},
				{Name: "method", Kind: compiler.ArgString},
				{Name: "bearer", Kind: compiler.ArgSecret},
				{Name: "authorization", Kind: compiler.ArgSecret},
			},
			"external.exec": {
				{Name: "cmd", Kind: compiler.ArgString},
				{Name: "command", Kind: compiler.ArgString},
			},
		},
	}
}

func Library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			Exec,
			HTTPRequest,
		},
	}
}

// ExecResult is the shape returned by Exec and the optional WASM action. It carries both
// the raw streams and, when stdout parses as JSON, the structured
// Output. Ok is a convenience flag for exit_code == 0.
type ExecResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
	OK       bool   `json:"ok"`
	Output   any    `json:"output,omitempty"`
}
