package events

import (
	"fmt"
	"reflect"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/compiler/contracts"
)

// GeneratedRoutesMetadataKey identifies serializable event routes emitted by a
// precompiled build. The value is []GeneratedRoute.
const GeneratedRoutesMetadataKey = "flow.event.generated_routes"

// GeneratedRoute is one precompiled event route declaration. Direct sink routes
// resolve SinkName through the generated executable's capability resolver.
// Pipeline routes carry their statically lowered handler action.
type GeneratedRoute struct {
	EventName string
	SinkName  string
	Pipeline  action.AnyAction
}

func materializeGeneratedRoutes(declarations []GeneratedRoute, specs []compiler.MountedEventSpec, resolver contracts.ActionResolver) (*compiledRouteSet, error) {
	specsByName := make(map[string]compiler.MountedEventSpec, len(specs))
	for _, spec := range specs {
		specsByName[spec.Name] = spec
	}
	routeSet := &compiledRouteSet{bySubject: make(map[string]compiledRoute, len(declarations))}
	for _, declaration := range declarations {
		spec, ok := specsByName[declaration.EventName]
		if !ok {
			return nil, xerr.Internal(fmt.Sprintf("@events: unknown event source %q", declaration.EventName))
		}
		if spec.PayloadType == nil {
			return nil, xerr.Internal(fmt.Sprintf("@events: event %q has no payload type", declaration.EventName))
		}
		payloadType := spec.PayloadType
		for payloadType.Kind() == reflect.Pointer {
			payloadType = payloadType.Elem()
		}
		if payloadType.Kind() != reflect.Struct {
			return nil, xerr.Internal(fmt.Sprintf("@events: event %q payload must be a struct", declaration.EventName))
		}
		compiled := compiledRoute{
			EventName:   spec.Name,
			Subject:     spec.Subject,
			BundleID:    spec.BundleID,
			PayloadType: reflect.PointerTo(payloadType),
		}
		if declaration.Pipeline != nil {
			projector, err := compiler.NewExpressionProjector(spec.PayloadType)
			if err != nil {
				return nil, xerr.Internal(fmt.Sprintf("@events: event %q payload cannot be projected to pipeline input: %v", declaration.EventName, err))
			}
			compiled.Pipeline = declaration.Pipeline
			compiled.Projector = projector
		} else {
			if resolver == nil {
				return nil, xerr.Internal("@events: action resolver is unavailable")
			}
			actionSink, exists := resolver.Action(declaration.SinkName)
			if !exists || actionSink == nil {
				return nil, xerr.Internal(fmt.Sprintf("@events: unknown event sink %q", declaration.SinkName))
			}
			sink := typedEventSink(actionSink)
			if sink == nil {
				return nil, xerr.Internal(fmt.Sprintf("@events: sink %q must implement the typed non-retaining event-sink contract", declaration.SinkName))
			}
			if sink.EventPayloadType() != compiled.PayloadType {
				return nil, xerr.Internal(fmt.Sprintf("@events: sink %q accepts %s; event %q publishes %s",
					declaration.SinkName, sink.EventPayloadType(), declaration.EventName, compiled.PayloadType))
			}
			compiled.Sink = sink
		}
		if _, duplicate := routeSet.bySubject[compiled.Subject]; duplicate {
			return nil, xerr.Internal(fmt.Sprintf("@events: publisher subject %q is already routed", compiled.Subject))
		}
		routeSet.bySubject[compiled.Subject] = compiled
	}
	return routeSet, nil
}

func typedEventSink(actionSink action.AnyAction) NonRetainingEventSink {
	for depth := 0; depth < 8 && actionSink != nil; depth++ {
		if sink, ok := actionSink.(NonRetainingEventSink); ok {
			return sink
		}
		wrapper, ok := actionSink.(compiler.ActionWrapper)
		if !ok {
			return nil
		}
		actionSink = wrapper.WrappedAction()
	}
	return nil
}
