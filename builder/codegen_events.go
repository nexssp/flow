package builder

import (
	"strings"

	"github.com/nexssp/flow/compiler"
	flowevents "github.com/nexssp/flow/extensions/events"
	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
)

func generatedEventRoutes(sourceName string, schemas map[string]schemaruntime.Schema, state *generatedLoweringState) ([]generatedEventRoute, error) {
	declarations := flowevents.RoutesFromMeta(state.meta)
	if len(declarations) == 0 {
		return nil, nil
	}
	routes := make([]generatedEventRoute, 0, len(declarations))
	for _, declaration := range declarations {
		route := generatedEventRoute{EventName: declaration.EventName, SinkName: declaration.SinkName}
		if _, isPipeline := strings.CutPrefix(declaration.SinkName, "pipeline."); isPipeline {
			definition, exists := state.pipelines[declaration.SinkName]
			if !exists {
				return nil, compiler.SourceError(declaration.SinkPosition, "@events: unknown pipeline handler %q", declaration.SinkName)
			}
			atom := &compiler.Atom{Name: definition.CanonicalName, Pos: declaration.SinkPosition}
			expression, err := generatedPipelineCallActionExpression(atom, definition, sourceName, schemas, state)
			if err != nil {
				return nil, err
			}
			route.PipelineAction = expression
		}
		routes = append(routes, route)
	}
	return routes, nil
}
