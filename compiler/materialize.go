package compiler

import (
	"context"

	"github.com/nexssp/kernel/action"
)

// MaterializePhase orders extension materializers within the compile lifecycle.
// Materializers in the same phase retain bundle registration order.
type MaterializePhase int

const (
	// MaterializeDeclarations mounts actions declared in extension metadata.
	// The zero value preserves the behavior of existing extension bundles.
	MaterializeDeclarations MaterializePhase = iota
	// MaterializeCompositions compiles declarations that consume mounted actions.
	MaterializeCompositions
)

// PipelineCompileReq describes one pipeline body to compile, including its
// resolved modifiers and type-analysis contracts.
type PipelineCompileReq struct {
	Name      string
	Source    string
	Modifiers []ModifierValue
	Input     TypeDescriptor
	Bindings  map[string]TypeDescriptor
	Output    *TypeDescriptor
}

// MaterializeReq passes context, metadata, and compiler to the materialization phase.
type MaterializeReq struct {
	Ctx      context.Context
	Meta     map[string]any
	Resolver CapabilityResolver
	Compile  func(PipelineCompileReq) (action.AnyAction, error)
	// EventSpecs are the alias-aware, bundle-owned event descriptors available
	// to this source during materialization.
	EventSpecs []MountedEventSpec
	Alias      string
	// Introspection enables retaining child-action relationships on materialized actions.
	Introspection bool
}

// Materializer converts declarations from meta into executable actions in the resolver.
type Materializer func(req MaterializeReq) error
