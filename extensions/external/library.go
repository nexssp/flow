// Package external provides three actions for calling code that lives
// outside the Flow process: exec (shell), http.request (HTTP client),
// and wasm (Wazero WASI modules). This is the polyglot escape hatch —
// any repository can expose a Bundle that wraps its own logic through
// one of these.
//
// Typical use:
//
//	external.exec(cmd: "python3 enhancer.py", input: .payload)
//	http.request(url: "https://api.example/v1/items", method: "GET")
//	external.wasm(path: "plugins/transform.wasm", input: .data)
package external

import (
	"embed"

	"github.com/nexssp/kernel/action"

	compiler "github.com/nexssp/flow/compiler"
)

const ID = "external"

//go:embed nflows
var fixturesFS embed.FS

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:        ID,
		Libraries: []action.Library{Library()},
		Fixtures:  fixturesFS,
		ArgSchemas: map[string][]compiler.ArgFieldSpec{
			"http.request": {
				{Name: "bearer", Kind: compiler.ArgSecret},
				{Name: "authorization", Kind: compiler.ArgSecret},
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
			WASM,
		},
	}
}

// ExecResult is the shape returned by Exec and WASM. It carries both
// the raw streams and, when stdout parses as JSON, the structured
// Output. Ok is a convenience flag for exit_code == 0.
type ExecResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
	OK       bool   `json:"ok"`
	Output   any    `json:"output,omitempty"`
}
