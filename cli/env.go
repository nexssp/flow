package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/nexssp/flow/cli/internal/termstyle"
)

type envVariable struct {
	name    string
	purpose string
}

// envGroups is the fixed inventory of configuration inputs read directly by
// NFlow. Inherited toolchain settings and application-selected keys are excluded.
var envGroups = []struct {
	title string
	vars  []envVariable
}{
	{
		title: "NFlow configuration",
		vars: []envVariable{
			{"NFLOW_GO_VERBOSE", "1 streams Go subprocess diagnostics and disables the progress spinner; default: quiet Go output."},
			{"NFLOW_GO_TIMEOUT", "Timeout per harness Go command, as a positive Go duration (e.g. 2m); default: 10m. Invalid values warn and use the default."},
			{"NFLOW_GO_PARALLEL", "Maximum parallel Go compiler workers; default: min(GOMAXPROCS, 4). Raise to speed builds when RAM allows, lower to 1-2 to reduce peak build memory."},
			{"NFLOW_HARNESS_TIMINGS", "Set to 1 to print harness prepare/build timing details to stderr."},
			{"NFLOW_STDIN_WAIT", "How long `run` waits for piped stdin to deliver its first byte before proceeding without it, as a non-negative Go duration (e.g. 2s); 0s waits indefinitely. Default: 250ms. Invalid values warn and use the default."},
			{"NFLOW_HARNESS_CACHE", "Harness cache root; empty/unset: OS user cache directory + nflow/harness, falling back to the temporary directory + nflow/harness."},
			{"NFLOW_HARNESS_CACHE_MAX_BYTES", "Harness cache disk budget in bytes for LRU eviction of cached runners; empty/unset: 10 GiB (10737418240); 0 disables eviction; invalid values warn and use the default."},
			{"NFLOW_HARNESS_CACHE_TTL", "Optional maximum age of cached harness runners as a Go duration (for example 720h); empty/unset or 0 disables age-based eviction; invalid or negative values warn and disable it."},
			{"NFLOW_HARNESS", "Internal child-runner marker; any non-empty value skips external harness delegation. Default: unset; do not set manually."},
			{"LOG_LEVEL", "CLI log threshold: debug, warn, error (case-insensitive); debug also shows the using NFlow notice when the current core is selected; default, empty or unrecognized: info."},
			{"LOG_FORMAT", "CLI log format: json (case-insensitive); default or any other value: text."},
		},
	},
	{
		title: "Standard variables also read directly by NFlow",
		vars: []envVariable{
			{"NO_COLOR", "Any non-empty value disables CLI and filesystem-stat colors; empty/unset: CLI renderers use color on a terminal."},
			{"GOBIN", "self up output directory; empty/unset: GOPATH/bin."},
			{"GOPATH", "self up fallback output base; empty/unset: query go env GOPATH, then use the current directory if unavailable."},
			{"GOWORK", "Workspace discovery: off disables it; an existing explicit file is used; otherwise search parent directories. Harness Go commands force off."},
			{"TEMP", "Additional system-temporary-directory check for local @require resolution; default: no additional match."},
			{"TMP", "Additional system-temporary-directory check for local @require resolution; default: no additional match."},
		},
	},
}

func init() {
	commands["env"] = func(_ context.Context, _ *invocation, args []string) int { return runEnv(args) }
	helpRegistry["env"] = helpText{
		Summary:  "Show NFlow environment settings, their set/unset state, purpose and defaults (not application secrets).",
		Usage:    "nflow env",
		Examples: []string{"nflow env"},
	}
}

func runEnv(args []string) int {
	if len(args) == 1 && wantsHelp(args) {
		PrintCommandHelp(os.Stdout, "env")
		return 0
	}
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: nflow env (no arguments; arbitrary environment lookups are not supported)")
		return 2
	}
	printEnv(os.Stdout, os.LookupEnv)
	return 0
}

func printEnv(w io.Writer, lookup func(string) (string, bool)) {
	style := termstyle.New(w)
	fmt.Fprint(w, style.Banner("ENV", "NFlow environment · current process"))
	fmt.Fprintln(w, style.Dim("  set = present (including empty values); unset = absent"))
	for _, group := range envGroups {
		fmt.Fprint(w, style.Section(group.title))
		for _, variable := range group.vars {
			value, set := lookup(variable.name)
			state, shown := style.Dim("unset"), style.Dim("-")
			if set {
				state = style.Green("set  ")
				shown = fmt.Sprintf("%q", value)
			}
			// Pad before adding ANSI escapes so columns remain aligned in a TTY.
			fmt.Fprintf(w, "  %s %s %s\n    %s\n\n", style.Bold(fmt.Sprintf("%-22s", variable.name)), state, shown, style.Dim(variable.purpose))
		}
	}
}
