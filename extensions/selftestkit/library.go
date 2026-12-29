// Package selftestkit ships the coverage fixtures the self-test suite
// references as `cov.*`. It is linked only into the selftest runner,
// so its actions never pollute the production resolver.
package selftestkit

import (
	"context"
	"embed"
	"encoding/json"
	"encoding/json/jsontext"
	"iter"
	"maps"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
	flowevents "github.com/nexssp/flow/extensions/events"
)

const ID = "selftestkit"

//go:embed nflows
var fixturesFS embed.FS

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(_ map[string]string) compiler.Bundle {
	return compiler.Bundle{
		ID:              ID,
		Libraries:       []action.Library{library()},
		Events:          fixtureEventSpecs(),
		Fixtures:        fixturesFS,
		SourceModules:   fixturesFS,
		ExportedModules: []string{"nflows/bundle_source--module.nflow"},
		SelfTest:        bundleSourceErrorSelfTests,
	}
}

// RuntimeBundle exposes the parser-free coverage fixtures to generated builds.
func RuntimeBundle(_ map[string]string) compiler.RuntimeBundle {
	events := fixtureEventSpecs()
	specs := make([]compiler.MountedEventSpec, 0, len(events))
	for _, event := range events {
		specs = append(specs, compiler.MountedEventSpec{
			Name:        event.Name,
			Subject:     event.Subject,
			BundleID:    ID,
			Description: event.Description,
			PayloadType: event.PayloadType,
		})
	}
	return compiler.RuntimeBundle{
		ID:         ID,
		Libraries:  []action.Library{library()},
		EventSpecs: specs,
	}
}

func fixtureEventSpecs() []compiler.EventSpec {
	return []compiler.EventSpec{{
		Name:        "selftestkit.events.fixture_ready",
		Subject:     "events.fixture_ready",
		Description: "Self-test event for typed route fixtures",
		PayloadType: reflect.TypeFor[fixtureReadyEvent](),
	}}
}

func bundleSourceErrorSelfTests() []compiler.SelfTestSection {
	cases := []struct {
		name, file, want string
	}{
		{"private source modules are rejected", "nflows/bundle_source--private-test.nflow", "private or not exported"},
		{"unknown bundle qualifiers are rejected", "nflows/bundle_source--unknown.nflow", "is not loaded"},
		{"private source module body compiles without import", "nflows/bundle_source--private.nflow", ""},
	}
	features := make([]compiler.SelfTestFeature, 0, len(cases))
	for _, tc := range cases {
		source, err := fixturesFS.ReadFile(tc.file)
		if err != nil {
			source = []byte("@include selftestkit:missing.nflow AS missing")
		}
		features = append(features, compiler.SelfTestFeature{
			Name:               tc.name,
			DSL:                string(source),
			SyntaxOnly:         tc.want == "",
			ExpectCompileError: tc.want,
			Source:             "selftestkit/" + tc.file,
		})
	}
	return []compiler.SelfTestSection{{Name: ID, Features: features}}
}

func library() action.Library {
	return action.Library{
		Name: ID,
		Actions: []action.AnyAction{
			covEcho(), covDouble(), covFast(), covSlow(), covFlaky(),
			covBoom(), covRecoverable(), covFailTimeout(), covFailUnavailable(),
			covStubAction(), covReset(), covIncrement(), covCount(), covTypedProjection(),
			covJSONValue(), covIntegerArray(), covFloat32(), covUint64Field(), covStringField(),
			covPublishFixtureEvent(), covAssertFixtureEvent(),
		},
		Sources: []action.AnyStreamAction{covItems()},
	}
}

type fixtureReadyEvent struct {
	Message string `json:"message"`
}

func covPublishFixtureEvent() action.AnyAction {
	return action.New("cov.publish_fixture_event", func(ctx context.Context, _ struct{}) (string, error) {
		if err := flowevents.PublishFromBundle(ctx, ID, "events.fixture_ready", &fixtureReadyEvent{Message: "fixture-ready"}); err != nil {
			return "", err
		}
		return "published", nil
	}).Description("Publish the test-only event used by typed route fixtures").Build()
}

func covAssertFixtureEvent() action.AnyAction {
	return flowevents.NewNonRetainingEventSink[fixtureReadyEvent]("cov.assert_fixture_event", func(_ context.Context, event *fixtureReadyEvent) error {
		if event.Message != "fixture-ready" {
			return xerr.Validation("typed event route received an unexpected payload")
		}
		return nil
	})
}

type covProjectionNested struct {
	RequestID string
}

type covProjectionResult struct {
	Stdout   string
	ExitCode int
	OK       bool
	Nested   covProjectionNested
	Items    []covProjectionNested
	Dynamic  any
}

func (result covProjectionResult) Summary() string { return result.Stdout }

type covFloat32Request struct {
	Score float32 `json:"score"`
}

type covUint64Request struct {
	Count uint64 `json:"count"`
}

type covStringRequest struct {
	Value string `json:"value"`
}

func covJSONValue() action.AnyAction {
	return action.New[jsontext.Value, string]("cov.json_value", func(_ context.Context, input jsontext.Value) (string, error) {
		var value any
		if err := json.Unmarshal([]byte(input), &value); err != nil {
			return "", err
		}
		switch value.(type) {
		case map[string]any:
			return "object", nil
		case []any:
			return "array", nil
		default:
			return "scalar", nil
		}
	}).Build()
}

func covIntegerArray() action.AnyAction {
	return action.New("cov.integer_array", func(_ context.Context, _ any) ([]int, error) {
		return []int{1, 2, 3}, nil
	}).Build()
}

func covFloat32() action.AnyAction {
	return action.New[covFloat32Request, string]("cov.float32", func(_ context.Context, input covFloat32Request) (string, error) {
		return strconv.FormatFloat(float64(input.Score), 'f', -1, 32), nil
	}).Build()
}

func covUint64Field() action.AnyAction {
	return action.New[covUint64Request, string]("cov.uint64_field", func(_ context.Context, input covUint64Request) (string, error) {
		return strconv.FormatUint(input.Count, 10), nil
	}).Build()
}

func covStringField() action.AnyAction {
	return action.New[covStringRequest, string]("cov.string_field", func(_ context.Context, input covStringRequest) (string, error) {
		return input.Value, nil
	}).Build()
}

func covTypedProjection() action.AnyAction {
	return action.New("cov.typed_projection", func(_ context.Context, _ any) (covProjectionResult, error) {
		return covProjectionResult{
			Stdout:   "typed result",
			ExitCode: 0,
			OK:       true,
			Nested:   covProjectionNested{RequestID: "request-42"},
			Items:    []covProjectionNested{{RequestID: "request-42"}},
			Dynamic:  map[string]any{"runtime_field": "available"},
		}, nil
	}).Build()
}

func covEcho() action.AnyAction {
	return action.New("cov.echo", func(_ context.Context, in map[string]any) (map[string]any, error) {
		out := make(map[string]any, len(in))
		maps.Copy(out, in)
		return out, nil
	}).Build()
}

func covDouble() action.AnyAction {
	return action.New("cov.double", func(_ context.Context, in map[string]any) (map[string]any, error) {
		n := 0
		switch v := in["n"].(type) {
		case int:
			n = v
		case int64:
			n = int(v)
		case float64:
			n = int(v)
		}
		out := make(map[string]any, len(in)+1)
		maps.Copy(out, in)
		out["value"] = n * 2
		return out, nil
	}).Build()
}

func covFast() action.AnyAction {
	return action.New("cov.fast", func(_ context.Context, in map[string]any) (map[string]any, error) {
		out := make(map[string]any, len(in)+1)
		maps.Copy(out, in)
		out["from"] = "cov.fast"
		return out, nil
	}).Build()
}

func covSlow() action.AnyAction {
	return action.New("cov.slow", func(_ context.Context, in map[string]any) (map[string]any, error) {
		time.Sleep(50 * time.Millisecond)
		out := make(map[string]any, len(in)+1)
		maps.Copy(out, in)
		out["from"] = "cov.slow"
		return out, nil
	}).Build()
}

var covFlakyCount atomic.Int32

func covFlaky() action.AnyAction {
	return action.New("cov.flaky", func(_ context.Context, in map[string]any) (map[string]any, error) {
		if covFlakyCount.Add(1) <= 2 {
			return nil, xerr.Unavailable("simulated transient")
		}
		out := make(map[string]any, len(in)+1)
		maps.Copy(out, in)
		out["ok"] = true
		return out, nil
	}).Build()
}

// Self-test fixtures run sequentially, so reset occurs only between pipelines.
// Atomic increments and reads keep concurrent service actions race-free.
var covCounter atomic.Int64

var covIncrementStarted = struct {
	sync.Mutex
	channel chan struct{}
	closed  bool
}{channel: make(chan struct{})}

func covReset() action.AnyAction {
	return action.New("cov.reset", func(_ context.Context, in any) (any, error) {
		covCounter.Store(0)
		covIncrementStarted.Lock()
		covIncrementStarted.channel = make(chan struct{})
		covIncrementStarted.closed = false
		covIncrementStarted.Unlock()
		return in, nil
	}).Description("Reset the self-test service counter").Build()
}

func covIncrement() action.AnyAction {
	return action.New("cov.increment", func(ctx context.Context, in any) (any, error) {
		if covCounter.Add(1) == 1 {
			covIncrementStarted.Lock()
			if !covIncrementStarted.closed {
				close(covIncrementStarted.channel)
				covIncrementStarted.closed = true
			}
			covIncrementStarted.Unlock()
		}
		contracts.SignalReady(ctx)
		<-ctx.Done()
		return in, ctx.Err()
	}).Description("Count, signal readiness, and wait for cancellation").Build()
}

func covCount() action.AnyAction {
	return action.New("cov.count", func(_ context.Context, _ any) (int64, error) {
		return covCounter.Load(), nil
	}).Description("Read the self-test service counter").Build()
}

func covBoom() action.AnyAction {
	return action.New("cov.boom", func(ctx context.Context, in any) (any, error) {
		if options, ok := in.(map[string]any); ok && options["wait_for_increment"] == true {
			covIncrementStarted.Lock()
			started := covIncrementStarted.channel
			covIncrementStarted.Unlock()
			select {
			case <-started:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, xerr.Internal("boom")
	}).Build()
}

func covRecoverable() action.AnyAction {
	return action.New("cov.recoverable", func(_ context.Context, _ any) (string, error) {
		return "recoverable", nil
	}).Build()
}

func covFailTimeout() action.AnyAction {
	return action.New("cov.fail.timeout", func(_ context.Context, _ any) (any, error) {
		return nil, xerr.Timeout("simulated timeout")
	}).Build()
}

func covFailUnavailable() action.AnyAction {
	return action.New("cov.fail.unavailable", func(_ context.Context, _ any) (any, error) {
		return nil, xerr.Unavailable("simulated unavailable")
	}).Build()
}

func covStubAction() action.AnyAction {
	return action.New("cov.stub", func(_ context.Context, in any) (any, error) {
		return in, nil
	}).Build()
}

func covItems() action.AnyStreamAction {
	return action.NewStream("cov.items", func(_ context.Context, _ struct{}) (iter.Seq2[string, error], error) {
		return func(yield func(string, error) bool) {
			for _, item := range []string{"item_1", "item_2", "item_3"} {
				if !yield(item, nil) {
					return
				}
			}
		}, nil
	})
}
