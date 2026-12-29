package runtime

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

// Env reads an environment variable. Accepts either a bare string
// (env "HOME") or an object with name and required fields.
var Env = action.New("runtime.env", func(_ context.Context, in any) (any, error) {
	name := ""
	required := false

	switch v := in.(type) {
	case string:
		name = strings.TrimSpace(v)
	case map[string]any:
		name = strings.TrimSpace(readStringArg(v, "name"))
		required = isTruthyArg(v, "required")
	default:
		return nil, xerr.BadRequest(fmt.Sprintf("env: expected a string or an object with 'name' (got %T)", in))
	}

	if name == "" {
		return nil, xerr.BadRequest(`env: name is required (use: env ( name: "HOME" ))`)
	}

	value, ok := os.LookupEnv(name)
	if !ok {
		if required {
			return nil, xerr.NotFound(fmt.Sprintf("env: %q is not set (required: true)", name))
		}
		return "", nil
	}
	return value, nil
}).Description("Read an environment variable (required: true fails if unset)").
	Tag("base", "runtime").
	Build()
