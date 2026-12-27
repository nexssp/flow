package runner

import (
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseRunOptionsSourceMode(t *testing.T) {
	options, err := ParseRunOptions([]string{
		"--json",
		"--custom", "value",
		"-vv",
		"--verbose",
		"--assert=result.ok",
		"--suppress-output",
	}, RunOptionsSource, func(string) bool { return false })
	if err != nil {
		t.Fatalf("ParseRunOptions source mode: %v", err)
	}
	if !reflect.DeepEqual(options.Flags, []string{"--json", "--custom=value", "-vv", "--verbose", "--assert=result.ok"}) {
		t.Fatalf("source Flags = %#v", options.Flags)
	}
	if options.Opts.Verbosity != 3 {
		t.Fatalf("source Verbosity = %d, want 3", options.Opts.Verbosity)
	}
	if !reflect.DeepEqual(options.Opts.Asserts, []string{"result.ok"}) {
		t.Fatalf("source Asserts = %#v, want [result.ok]", options.Opts.Asserts)
	}
	if options.Opts.Stdout != io.Discard || options.ShowBanner {
		t.Fatalf("source suppress/json options = stdout %v, showBanner %t", options.Opts.Stdout, options.ShowBanner)
	}
	if len(options.Payload) != 0 {
		t.Fatalf("source Payload = %#v, want empty", options.Payload)
	}
}

func TestParseRunOptionsSourceInfoCommand(t *testing.T) {
	for _, test := range []struct {
		name           string
		declared       bool
		wantInfo       bool
		wantShowBanner bool
		wantFlags      []string
	}{
		{name: "workflow command", declared: true, wantInfo: false, wantShowBanner: true, wantFlags: []string{"info"}},
		{name: "runner info", declared: false, wantInfo: true, wantShowBanner: false, wantFlags: nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			options, err := ParseRunOptions([]string{"info"}, RunOptionsSource, func(string) bool { return test.declared })
			if err != nil {
				t.Fatalf("ParseRunOptions source info: %v", err)
			}
			if options.Opts.Info != test.wantInfo || options.ShowBanner != test.wantShowBanner || !reflect.DeepEqual(options.Flags, test.wantFlags) {
				t.Fatalf("source info options = info %t, banner %t, flags %#v; want %t, %t, %#v",
					options.Opts.Info, options.ShowBanner, options.Flags, test.wantInfo, test.wantShowBanner, test.wantFlags)
			}
		})
	}
}

func TestParseRunOptionsGeneratedMode(t *testing.T) {
	options, err := ParseRunOptions([]string{
		"--json",
		"--suppress-output",
		"-vv",
		"--verbose",
		`{"items":[1]}`,
	}, RunOptionsGenerated, nil)
	if err != nil {
		t.Fatalf("ParseRunOptions generated mode: %v", err)
	}
	if options.Opts.Verbosity != 3 {
		t.Fatalf("generated Verbosity = %d, want 3", options.Opts.Verbosity)
	}
	if options.Opts.Stdout != io.Discard || options.ShowBanner {
		t.Fatalf("generated suppress/json options = stdout %v, showBanner %t", options.Opts.Stdout, options.ShowBanner)
	}
	if !reflect.DeepEqual(options.Payload, map[string]any{"items": []any{float64(1)}}) {
		t.Fatalf("generated Payload = %#v", options.Payload)
	}
	help, err := ParseRunOptions([]string{"--json", "--help"}, RunOptionsGenerated, nil)
	if err != nil || !help.Help {
		t.Fatalf("generated help options = %#v, err %v; want Help true", help, err)
	}
	preserve, err := ParseRunOptions([]string{"--preserve-stdin"}, RunOptionsGenerated, nil)
	if err != nil || !preserve.PreserveStdin {
		t.Fatalf("generated --preserve-stdin options = %#v, err %v; want PreserveStdin true", preserve, err)
	}
	approval, err := ParseRunOptions([]string{"--approval=review"}, RunOptionsGenerated, nil)
	if err != nil || approval.Opts.ApprovalToken != "review" {
		t.Fatalf("generated --approval= options = %#v, err %v; want token review", approval, err)
	}
	approval, err = ParseRunOptions([]string{"--approval", "review", "--json"}, RunOptionsGenerated, nil)
	if err != nil || approval.Opts.ApprovalToken != "review" || approval.ShowBanner {
		t.Fatalf("generated --approval options = %#v, err %v; want token review and --json applied", approval, err)
	}
}

type generatedCommandBinderStub struct {
	commands  []string
	arguments []string
}

func (b *generatedCommandBinderStub) LookupFlag(string) (canonical string, isBool, ok bool) {
	return "", false, false
}

func (b *generatedCommandBinderStub) BindFlag(alias, _ string) error {
	return fmt.Errorf("unexpected flag: -%s", alias)
}

func (b *generatedCommandBinderStub) BindArgument(value string) error {
	b.arguments = append(b.arguments, value)
	return nil
}

func (b *generatedCommandBinderStub) DeclaresCommand(command string) bool {
	return slices.Contains(b.commands, command)
}

func (b *generatedCommandBinderStub) Finish() (GeneratedCLIValues, error) {
	return GeneratedCLIValues{Arguments: b.arguments}, nil
}

func TestParseRunOptionsGeneratedBindsDashPrefixedCommand(t *testing.T) {
	binder := &generatedCommandBinderStub{commands: []string{"version", "--version"}}
	_, err := ParseRunOptionsWithCLI([]string{"--json", "--version"}, RunOptionsGenerated, nil, binder)
	if err != nil {
		t.Fatalf("ParseRunOptionsWithCLI: %v", err)
	}
	if !reflect.DeepEqual(binder.arguments, []string{"--version"}) {
		t.Fatalf("bound arguments = %#v, want [--version]", binder.arguments)
	}
}

func TestParseRunOptionsGeneratedModeRejectsUnsupportedInputs(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{args: []string{"--assert=true"}, want: "do not include Flow assertion evaluators"},
		{args: []string{"--assert", "x"}, want: "do not include Flow assertion evaluators"},
		{args: []string{"--unknown"}, want: `flag "--unknown" is unsupported`},
		{args: []string{"positional"}, want: `positional argument "positional" is unsupported`},
		{args: []string{"{not-json"}, want: "invalid JSON payload"},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			_, err := ParseRunOptions(test.args, RunOptionsGenerated, nil)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("ParseRunOptions(%#v) error = %v, want substring %q", test.args, err, test.want)
			}
		})
	}
}
