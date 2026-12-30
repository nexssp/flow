package generatedcli_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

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

func commandRequestDefinition() generatedcli.Definition {
	return generatedcli.Definition{
		Flags: []generatedcli.Flag{
			{Name: "theme", Aliases: []string{"theme", "t"}, Type: "string", Default: "light", Config: true},
		},
		Commands: []generatedcli.Command{
			{
				Name:        "chat",
				Aliases:     []string{"say"},
				Description: "Run one chat turn",
				HasSchema:   true,
				Flags: []generatedcli.Flag{
					{Name: "session", Aliases: []string{"session", "s"}, Type: "string", RequestField: true, Default: "cli"},
					{Name: "approve_writes", Aliases: []string{"approve-writes"}, Type: "bool", RequestField: true, Required: true, Default: "false"},
					{Name: "retries", Aliases: []string{"retries", "r"}, Type: "int", RequestField: true},
					{Name: "ratio", Aliases: []string{"ratio"}, Type: "float64", RequestField: true},
					{Name: "wait", Aliases: []string{"wait"}, Type: "duration", RequestField: true},
					{Name: "tags", Aliases: []string{"tag"}, Type: "[]string", RequestField: true},
					{Name: "numbers", Aliases: []string{"numbers"}, Type: "[]int", RequestField: true},
					{Name: "durations", Aliases: []string{"durations"}, Type: "[]duration", RequestField: true},
					{Name: "mode", Aliases: []string{"mode"}, Type: "string", RequestField: true, Enum: []string{"idle", "busy"}},
				},
				Arguments: []generatedcli.Argument{
					{Index: 1, Name: "text", Type: "string", Required: true, RequestField: true},
				},
			},
			{
				Name:      "status",
				HasSchema: true,
				Flags: []generatedcli.Flag{
					{Name: "session", Aliases: []string{"session"}, Type: "bool", RequestField: true},
				},
			},
		},
	}
}

func TestBinderCommandScopedTypedRequestAndHelpSelection(t *testing.T) {
	binder, err := generatedcli.New(commandRequestDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New: %v", err)
	}
	options, err := runner.ParseRunOptionsWithCLI([]string{
		"--json", "--theme=dark", "chat", "hello",
		"--session", "s1", "--approve-writes=false", "--retries", "-7",
		"--ratio=2.5", "--wait=1500ms", "--tag=a,b", "-s", "replaced",
		"--tag=c", "--numbers=1,2", "--durations=1s,250ms", "--mode=busy",
	}, runner.RunOptionsGenerated, nil, binder)
	if err != nil {
		t.Fatalf("ParseRunOptionsWithCLI: %v", err)
	}
	if options.GeneratedCLI.Command != "chat" {
		t.Fatalf("Command = %q, want chat", options.GeneratedCLI.Command)
	}
	if options.GeneratedCLI.Flags["theme"] != "dark" || options.GeneratedCLI.Flags["session"] != "replaced" {
		t.Fatalf("bound flags = %#v", options.GeneratedCLI.Flags)
	}
	wantRequest := map[string]any{
		"text":           "hello",
		"session":        "replaced",
		"approve_writes": false,
		"retries":        int64(-7),
		"ratio":          float64(2.5),
		"wait":           1500 * time.Millisecond,
		"tags":           []string{"a", "b", "c"},
		"numbers":        []any{int64(1), int64(2)},
		"durations":      []any{time.Second, 250 * time.Millisecond},
		"mode":           "busy",
	}
	if !reflect.DeepEqual(options.GeneratedCLI.Request, wantRequest) {
		t.Fatalf("Request = %#v, want %#v", options.GeneratedCLI.Request, wantRequest)
	}

	statusBinder, err := generatedcli.New(commandRequestDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New status: %v", err)
	}
	statusOptions, err := runner.ParseRunOptionsWithCLI([]string{"status", "--session"}, runner.RunOptionsGenerated, nil, statusBinder)
	if err != nil {
		t.Fatalf("status parse: %v", err)
	}
	if statusOptions.GeneratedCLI.Command != "status" ||
		!reflect.DeepEqual(statusOptions.GeneratedCLI.Request, map[string]any{"session": true}) {
		t.Fatalf("status values = %#v", statusOptions.GeneratedCLI)
	}

	helpBinder, err := generatedcli.New(commandRequestDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New help: %v", err)
	}
	helpOptions, err := runner.ParseRunOptionsWithCLI([]string{"chat", "--help"}, runner.RunOptionsGenerated, nil, helpBinder)
	if err != nil {
		t.Fatalf("help parse: %v", err)
	}
	if !helpOptions.Help || helpOptions.GeneratedCLI.Command != "chat" {
		t.Fatalf("help values = %#v", helpOptions.GeneratedCLI)
	}
}

func TestBinderCommandRequestRequiredWaivedForRuntimeMerge(t *testing.T) {
	binder, err := generatedcli.New(commandRequestDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New: %v", err)
	}
	options, err := runner.ParseRunOptionsWithCLI([]string{"chat"}, runner.RunOptionsGenerated, nil, binder)
	if err != nil {
		t.Fatalf("schema-required CLI fields must be checked after payload/default merge: %v", err)
	}
	if options.GeneratedCLI.Request != nil {
		t.Fatalf("Request = %#v, want nil for absent CLI values", options.GeneratedCLI.Request)
	}
}

func TestBinderJSONPayloadPositionalPrecedenceAndHelp(t *testing.T) {
	binder, err := generatedcli.New(commandRequestDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New: %v", err)
	}
	options, err := runner.ParseRunOptionsWithCLI([]string{"--json", "chat", `{"raw":true}`}, runner.RunOptionsGenerated, nil, binder)
	if err != nil {
		t.Fatalf("parse JSON-looking positional: %v", err)
	}
	if len(options.Payload) != 0 || options.GeneratedCLI.Request["text"] != `{"raw":true}` {
		t.Fatalf("payload=%#v request=%#v", options.Payload, options.GeneratedCLI.Request)
	}

	payloadBinder, err := generatedcli.New(commandRequestDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New payload: %v", err)
	}
	payloadOptions, err := runner.ParseRunOptionsWithCLI([]string{"--json", "chat", "hello", `{"session":"from-json"}`, "status"}, runner.RunOptionsGenerated, nil, payloadBinder)
	if err == nil {
		t.Fatalf("expected trailing positional to fail, got %#v", payloadOptions)
	}
	if !strings.Contains(err.Error(), "unexpected positional argument") {
		t.Fatalf("trailing positional error = %v", err)
	}

	payloadOnlyBinder, err := generatedcli.New(commandRequestDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New payload only: %v", err)
	}
	payloadOnly, err := runner.ParseRunOptionsWithCLI([]string{"--json", "chat", "hello", `{"session":"from-json"}`}, runner.RunOptionsGenerated, nil, payloadOnlyBinder)
	if err != nil {
		t.Fatalf("parse trailing JSON payload: %v", err)
	}
	if payloadOnly.Payload["session"] != "from-json" || payloadOnly.GeneratedCLI.Request["text"] != "hello" {
		t.Fatalf("payload=%#v request=%#v", payloadOnly.Payload, payloadOnly.GeneratedCLI.Request)
	}

	helpBinder, err := generatedcli.New(commandRequestDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New help: %v", err)
	}
	helpOptions, err := runner.ParseRunOptionsWithCLI([]string{"chat", "--help"}, runner.RunOptionsGenerated, nil, helpBinder)
	if err != nil {
		t.Fatalf("help parse: %v", err)
	}
	if !helpOptions.Help || helpOptions.GeneratedCLI.Command != "chat" {
		t.Fatalf("help options = %#v", helpOptions)
	}
}

func TestBinderRequiresCommandAndRejectsUnknown(t *testing.T) {
	definition := generatedcli.Definition{Commands: []generatedcli.Command{{Name: "hello"}}}
	for _, test := range []struct {
		args []string
		want string
	}{
		{args: nil, want: "command required"},
		{args: []string{"missing"}, want: `unknown command "missing"`},
	} {
		binder, err := generatedcli.New(definition)
		if err != nil {
			t.Fatalf("generatedcli.New: %v", err)
		}
		for _, arg := range test.args {
			if bindErr := binder.BindArgument(arg); bindErr != nil {
				t.Fatalf("BindArgument(%q): %v", arg, bindErr)
			}
		}
		if _, err := binder.Finish(); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("Finish error = %v, want %q", err, test.want)
		}
	}
}

func defaultCommandDefinition() generatedcli.Definition {
	return generatedcli.Definition{
		Commands: []generatedcli.Command{
			{
				Name:      "",
				Default:   true,
				HasSchema: true,
				Flags: []generatedcli.Flag{
					{Name: "session", Aliases: []string{"session", "s"}, Type: "string", RequestField: true},
					{Name: "root_only", Aliases: []string{"root-only"}, Type: "string", RequestField: true},
				},
				Arguments: []generatedcli.Argument{
					{Index: 1, Name: "text", Type: "string", Required: true, RequestField: true},
				},
			},
			{
				Name:      "chat",
				HasSchema: true,
				Flags: []generatedcli.Flag{
					{Name: "session", Aliases: []string{"session", "s"}, Type: "string", RequestField: true},
				},
			},
		},
	}
}

func TestBinderDefaultCommandDoesNotConsumeJSONBeforeNamedCommand(t *testing.T) {
	binder, err := generatedcli.New(defaultCommandDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New: %v", err)
	}
	options, err := runner.ParseRunOptionsWithCLI(
		[]string{"--json", `{"a":1}`, "chat", "--session=x"},
		runner.RunOptionsGenerated, nil, binder,
	)
	if err != nil {
		t.Fatalf("ParseRunOptionsWithCLI: %v", err)
	}
	if options.GeneratedCLI.Command != "chat" || options.Payload["a"] != float64(1) ||
		!reflect.DeepEqual(options.GeneratedCLI.Request, map[string]any{"session": "x"}) {
		t.Fatalf("named command after JSON payload = %#v payload=%#v", options.GeneratedCLI, options.Payload)
	}

	defaultOnlyBinder, err := generatedcli.New(defaultCommandDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New default only: %v", err)
	}
	defaultOnly, err := runner.ParseRunOptionsWithCLI(
		[]string{"--json", `{"raw":true}`}, runner.RunOptionsGenerated, nil, defaultOnlyBinder,
	)
	if err != nil {
		t.Fatalf("default-only JSON payload: %v", err)
	}
	if defaultOnly.GeneratedCLI.Command != "" || defaultOnly.Payload["raw"] != true ||
		defaultOnly.GeneratedCLI.Request != nil {
		t.Fatalf("JSON-looking token before explicit command must remain payload: %#v payload=%#v", defaultOnly.GeneratedCLI, defaultOnly.Payload)
	}

	terminatedBinder, err := generatedcli.New(defaultCommandDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New terminated: %v", err)
	}
	terminated, err := runner.ParseRunOptionsWithCLI(
		[]string{"--json", "--", `{"raw":true}`}, runner.RunOptionsGenerated, nil, terminatedBinder,
	)
	if err != nil {
		t.Fatalf("-- terminated JSON-looking positional: %v", err)
	}
	if terminated.GeneratedCLI.Request["text"] != `{"raw":true}` || len(terminated.Payload) != 0 {
		t.Fatalf("terminated positional = %#v payload=%#v", terminated.GeneratedCLI, terminated.Payload)
	}
}

func TestBinderDefaultCommandFlagsBeforeNamedCommand(t *testing.T) {
	binder, err := generatedcli.New(defaultCommandDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New: %v", err)
	}
	options, err := runner.ParseRunOptionsWithCLI(
		[]string{"--json", "--session=x", "chat"}, runner.RunOptionsGenerated, nil, binder,
	)
	if err != nil {
		t.Fatalf("transfer default flag to named command: %v", err)
	}
	if options.GeneratedCLI.Command != "chat" ||
		!reflect.DeepEqual(options.GeneratedCLI.Request, map[string]any{"session": "x"}) {
		t.Fatalf("transferred request = %#v", options.GeneratedCLI.Request)
	}

	defaultBinder, err := generatedcli.New(defaultCommandDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New default flag: %v", err)
	}
	defaultOptions, err := runner.ParseRunOptionsWithCLI(
		[]string{"--json", "--session=x"}, runner.RunOptionsGenerated, nil, defaultBinder,
	)
	if err != nil {
		t.Fatalf("default command flag: %v", err)
	}
	if defaultOptions.GeneratedCLI.Command != "" ||
		!reflect.DeepEqual(defaultOptions.GeneratedCLI.Request, map[string]any{"session": "x"}) {
		t.Fatalf("default command flag request = %#v", defaultOptions.GeneratedCLI.Request)
	}

	mismatchBinder, err := generatedcli.New(defaultCommandDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New mismatch: %v", err)
	}
	if _, err := runner.ParseRunOptionsWithCLI(
		[]string{"--root-only=x", "chat"}, runner.RunOptionsGenerated, nil, mismatchBinder,
	); err == nil || !strings.Contains(err.Error(), "scoped to the default command") {
		t.Fatalf("default-only flag before named command error = %v", err)
	}
}

func TestBinderDefaultCommandPositionalDoesNotLaterSelectCommand(t *testing.T) {
	binder, err := generatedcli.New(defaultCommandDefinition())
	if err != nil {
		t.Fatalf("generatedcli.New: %v", err)
	}
	if _, err := runner.ParseRunOptionsWithCLI(
		[]string{"--json", "foo", "chat"}, runner.RunOptionsGenerated, nil, binder,
	); err == nil || !strings.Contains(err.Error(), "unexpected positional argument") {
		t.Fatalf("default positional followed by command-name token error = %v", err)
	}
}
