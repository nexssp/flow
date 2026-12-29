package generatedcli_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/flow/runner"
	"github.com/nexssp/flow/runner/generatedcli"
)

func bindForTest(t *testing.T, definition generatedcli.Definition, args ...string) (resultValues map[string]string, positionals []string, err error) {
	t.Helper()
	binder, newErr := generatedcli.New(definition)
	if newErr != nil {
		t.Fatalf("generatedcli.New: %v", newErr)
	}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			for _, positional := range args[index+1:] {
				if bindErr := binder.BindArgument(positional); bindErr != nil {
					t.Fatalf("BindArgument(%q): %v", positional, bindErr)
				}
			}
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			if bindErr := binder.BindArgument(arg); bindErr != nil {
				t.Fatalf("BindArgument(%q): %v", arg, bindErr)
			}
			continue
		}
		key, value, hasEquals := splitTestFlag(arg)
		_, isBool, ok := binder.LookupFlag(key)
		if !ok {
			return nil, nil, &testBindError{message: "unknown flag: -" + key}
		}
		switch {
		case hasEquals:
			if isBool && value == "" {
				value = "true"
			}
		case isBool:
			value = "true"
			if index+1 < len(args) && (args[index+1] == "true" || args[index+1] == "false") {
				index++
				value = args[index]
			}
		case index+1 < len(args) && (!strings.HasPrefix(args[index+1], "-") || isNegative(args[index+1])):
			index++
			value = args[index]
		default:
			return nil, nil, &testBindError{message: "flag -" + key + " requires a value"}
		}
		if bindErr := binder.BindFlag(key, value); bindErr != nil {
			return nil, nil, bindErr
		}
	}
	bound, finishErr := binder.Finish()
	if finishErr != nil {
		return nil, nil, finishErr
	}
	return bound.Flags, bound.Arguments, nil
}

type testBindError struct{ message string }

func (e *testBindError) Error() string { return e.message }

func splitTestFlag(arg string) (key, value string, hasEquals bool) {
	trimmed := strings.TrimLeft(arg, "-")
	key, value, hasEquals = strings.Cut(trimmed, "=")
	return key, value, hasEquals
}

func isNegative(value string) bool {
	return len(value) > 1 && value[0] == '-' && (value[1] == '.' || value[1] >= '0' && value[1] <= '9')
}

func TestBinderFlagsAliasesBooleansRepeatsAndTerminator(t *testing.T) {
	definition := generatedcli.Definition{
		Flags: []generatedcli.Flag{
			{Name: "name", Aliases: []string{"n"}, Type: "string", Required: true},
			{Name: "count", Aliases: []string{"c"}, Type: "int"},
			{Name: "force", Aliases: []string{"f"}, Type: "bool"},
			{Name: "tag", Type: "[]string"},
			{Name: "config_key", Aliases: []string{"k"}, Type: "string", Default: "default", Config: true},
		},
		Arguments: []generatedcli.Argument{
			{Index: 1, Required: true},
			{Index: 2, Required: false, Default: "fallback"},
		},
	}
	flags, positionals, err := bindForTest(t, definition,
		"--name", "first", "-n=last",
		"--count", "-10",
		"-f",
		"--tag=a,b", "--tag", "c",
		"--config_key=override",
		"--", "one", "-two",
	)
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	want := map[string]string{
		"name": "last", "count": "-10", "force": "true",
		"tag": "a,b,c", "config_key": "override",
	}
	if !reflect.DeepEqual(flags, want) {
		t.Fatalf("flags = %#v, want %#v", flags, want)
	}
	if !reflect.DeepEqual(positionals, []string{"one", "-two"}) {
		t.Fatalf("positionals = %#v", positionals)
	}
}

func TestBinderBoolExplicitFalseAndOptionalPositionals(t *testing.T) {
	definition := generatedcli.Definition{
		Flags: []generatedcli.Flag{
			{Name: "force", Type: "bool"},
		},
		Arguments: []generatedcli.Argument{
			{Index: 1, Required: false, Default: "fallback"},
		},
	}
	flags, positionals, err := bindForTest(t, definition, "--force=false")
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	if flags["force"] != "false" || len(positionals) != 0 {
		t.Fatalf("flags=%#v positionals=%#v", flags, positionals)
	}
}

func TestBinderRequiredAndPositionalErrors(t *testing.T) {
	flagsDefinition := generatedcli.Definition{
		Flags: []generatedcli.Flag{{Name: "name", Required: true}},
	}
	if _, _, err := bindForTest(t, flagsDefinition); err == nil ||
		!strings.Contains(err.Error(), "missing required @flag.name") ||
		!strings.Contains(err.Error(), "provided: none") {
		t.Fatalf("missing required flag error = %v", err)
	}
	positionalDefinition := generatedcli.Definition{
		Arguments: []generatedcli.Argument{{Index: 1, Required: true}},
	}
	if _, _, err := bindForTest(t, positionalDefinition); err == nil ||
		!strings.Contains(err.Error(), "missing required positional argument 1") {
		t.Fatalf("missing positional error = %v", err)
	}
	if _, _, err := bindForTest(t, positionalDefinition, "one", "two"); err == nil ||
		!strings.Contains(err.Error(), "unexpected positional argument") {
		t.Fatalf("extra positional error = %v", err)
	}
}

func TestBinderCommandsAndAliasConflict(t *testing.T) {
	definition := generatedcli.Definition{
		Commands: []generatedcli.Command{
			{Name: "hello", Aliases: []string{"hi"}, Description: "Greet someone"},
		},
	}
	binder, err := generatedcli.New(definition)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !binder.DeclaresCommand("hi") || binder.DeclaresCommand("missing") {
		t.Fatalf("DeclaresCommand results are wrong")
	}
	if err := binder.BindArgument("hi"); err != nil {
		t.Fatalf("BindArgument: %v", err)
	}
	values, err := binder.Finish()
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if values.Command != "hello" {
		t.Fatalf("Command = %q, want hello", values.Command)
	}
	conflict := generatedcli.Definition{
		Flags: []generatedcli.Flag{
			{Name: "one", Aliases: []string{"x"}},
			{Name: "two", Aliases: []string{"x"}},
		},
	}
	if _, err := generatedcli.New(conflict); err == nil || !strings.Contains(err.Error(), "CLI flag aliases conflict") {
		t.Fatalf("alias conflict error = %v", err)
	}
}

func TestParseRunOptionsWithStaticBinder(t *testing.T) {
	definition := generatedcli.Definition{
		Flags: []generatedcli.Flag{
			{Name: "name", Aliases: []string{"n"}, Type: "string", Required: true},
			{Name: "force", Aliases: []string{"f"}, Type: "bool"},
			{Name: "greeting", Aliases: []string{"g"}, Type: "string", Default: "hello", Config: true},
		},
		Arguments: []generatedcli.Argument{{Index: 1, Required: true}},
	}
	binder, err := generatedcli.New(definition)
	if err != nil {
		t.Fatalf("generatedcli.New: %v", err)
	}
	options, err := runner.ParseRunOptionsWithCLI([]string{
		"--json",
		"--preserve-stdin",
		"--approval=review",
		"--name", "Ada",
		"-f",
		"--greeting=hi",
		"Alice",
	}, runner.RunOptionsGenerated, nil, binder)
	if err != nil {
		t.Fatalf("ParseRunOptionsWithCLI: %v", err)
	}
	if !options.PreserveStdin {
		t.Fatal("PreserveStdin = false, want true")
	}
	if options.Opts.ApprovalToken != "review" {
		t.Fatalf("ApprovalToken = %q, want review", options.Opts.ApprovalToken)
	}
	if options.GeneratedCLI.Flags["name"] != "Ada" ||
		options.GeneratedCLI.Flags["force"] != "true" ||
		options.GeneratedCLI.Flags["greeting"] != "hi" {
		t.Fatalf("bound flags = %#v", options.GeneratedCLI.Flags)
	}
	if !reflect.DeepEqual(options.GeneratedCLI.Arguments, []string{"Alice"}) {
		t.Fatalf("bound arguments = %#v", options.GeneratedCLI.Arguments)
	}
	if options.GeneratedCLI.ConfigDefaults["greeting"] != "hello" {
		t.Fatalf("config defaults = %#v", options.GeneratedCLI.ConfigDefaults)
	}

	unknownBinder, err := generatedcli.New(definition)
	if err != nil {
		t.Fatalf("generatedcli.New: %v", err)
	}
	_, err = runner.ParseRunOptionsWithCLI([]string{"--unknown=x"}, runner.RunOptionsGenerated, nil, unknownBinder)
	if err == nil || !strings.Contains(err.Error(), "unknown flag: -unknown") {
		t.Fatalf("unknown flag error = %v", err)
	}
	missingBinder, err := generatedcli.New(definition)
	if err != nil {
		t.Fatalf("generatedcli.New: %v", err)
	}
	_, err = runner.ParseRunOptionsWithCLI([]string{"--name=Ada", "--preserve-stdin"}, runner.RunOptionsGenerated, nil, missingBinder)
	if err == nil || !strings.Contains(err.Error(), "missing required positional argument 1") {
		t.Fatalf("missing positional error = %v", err)
	}
}
