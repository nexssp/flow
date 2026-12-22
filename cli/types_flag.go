package cli

import (
	"errors"
	"fmt"
	"strings"
)

const typesFlag = "--types"

// extractTypeModeFlags removes --types=... from a command flag slice. It
// accepts both --types=strict and --types strict, and leaving no --types flag
// means the default compatibility mode.
func extractTypeModeFlags(flags []string) (strict bool, remaining []string, err error) {
	remaining = make([]string, 0, len(flags))
	seen := false
	for index := 0; index < len(flags); index++ {
		arg := flags[index]
		var value string
		switch {
		case arg == typesFlag:
			next := ""
			if index+1 < len(flags) {
				next = flags[index+1]
			}
			if next == "" || strings.HasPrefix(next, "-") {
				return false, nil, errors.New("--types requires a value: strict or default")
			}
			index++
			value = next
		case strings.HasPrefix(arg, typesFlag+"="):
			value = strings.TrimPrefix(arg, typesFlag+"=")
		default:
			remaining = append(remaining, arg)
			continue
		}
		if seen {
			return false, nil, errors.New("--types may only be supplied once")
		}
		seen = true
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "", "default", "lenient":
			strict = false
		case "strict":
			strict = true
		default:
			return false, nil, fmt.Errorf("unknown --types value %q (want strict or default)", value)
		}
	}
	return strict, remaining, nil
}
