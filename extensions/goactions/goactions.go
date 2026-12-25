// Package goactions defines the build-time @go action declaration.
package goactions

import (
	"context"
	"fmt"
	"strings"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/goactions/codegen"
	"github.com/nexssp/flow/extensions/goactions/internal/model"
)

const (
	ID            = "goactions"
	metadataKey   = model.MetadataKey
	actionLibrary = "go"
)

// ActionSource is a Go implementation captured from one @go action block.
type ActionSource = model.ActionSource

// ActionsFromMeta returns a copy of source-defined Go actions in metadata.
func ActionsFromMeta(meta map[string]any) []ActionSource {
	return model.ActionsFromMeta(meta)
}

// HasGeneratedBundle reports whether the generated inline-action bundle is present.
func HasGeneratedBundle(bundles []compiler.Bundle) bool {
	for index := range bundles {
		if bundles[index].ID == codegen.GeneratedBundleID {
			return true
		}
	}
	return false
}

// MaskSource replaces @go action blocks with spaces while preserving byte offsets.
func MaskSource(source string) string { return model.MaskSource(source) }

// Directive parses a source-defined action block. Its Go source is compiled by
// nflow build or the cached source-mode harness; in-process runs without a
// generated bundle use an unavailable placeholder.
var Directive = compiler.Directive{
	Name:               "go",
	Example:            "@go action normalizeUser\nfunc NormalizeUser(ctx context.Context, input User) (User, error) { ... }\n@end",
	Handler:            handleDirective,
	OpaqueBlock:        true,
	FindOpaqueBlockEnd: model.FindBlockEnd,
}

func handleDirective(_ context.Context, req compiler.DirectiveReq) (compiler.DirectiveRes, error) {
	position := compiler.Position{File: req.File, Line: req.I + 1}
	if req.I < 0 || req.I >= len(req.Lines) {
		return compiler.DirectiveRes{}, compiler.SourceError(position, "@go: directive header is unavailable")
	}
	name, err := model.ParseHeader(req.Lines[req.I])
	if err != nil {
		return compiler.DirectiveRes{}, compiler.SourceError(position, "@go: %v", err)
	}
	end, found := model.FindBlockEnd(req.Lines, req.I)
	if !found {
		return compiler.DirectiveRes{Next: len(req.Lines)}, compiler.SourceError(position, "@go action %q: missing @end", name)
	}
	function := model.ExportedName(name)
	if err := req.Declare("go action", name); err != nil {
		if _, positioned := compiler.PositionOf(err); !positioned {
			return compiler.DirectiveRes{Next: end + 1}, compiler.SourceError(position, "%v", err)
		}
		return compiler.DirectiveRes{Next: end + 1}, err
	}

	body := strings.Join(req.Lines[req.I+1:end], "\n")
	actions := ActionsFromMeta(req.Out)
	actions = append(actions, ActionSource{
		Name: name, Function: function, Source: body, Position: position,
	})
	req.Out[metadataKey] = actions

	blockEnd := req.Offset(end, len(req.Lines[end]))
	req.RecordBlock(compiler.SourceBlock{
		Kind:       "go action",
		Span:       compiler.SourceSpan{Start: req.Offset(req.I, 0), End: blockEnd},
		HeaderSpan: compiler.SourceSpan{Start: req.Offset(req.I, 0), End: req.Offset(req.I, len(req.Lines[req.I]))},
		BodySpan:   compiler.SourceSpan{Start: req.Offset(req.I+1, 0), End: req.Offset(end, 0)},
	})
	blank := make([]int, 0, end-req.I+1)
	for line := req.I; line <= end; line++ {
		blank = append(blank, line)
	}
	return compiler.DirectiveRes{Next: end + 1, BlankLines: blank}, nil
}

func materialize(req compiler.MaterializeReq) error {
	plan, err := codegen.ParseAndValidate(req.Meta)
	if err != nil {
		return err
	}
	if len(plan.Actions) == 0 {
		return nil
	}
	if err := rejectImportedActions(req.Meta, make(map[*compiler.PreparedSource]struct{})); err != nil {
		return err
	}

	placeholders := make([]action.AnyAction, 0, len(plan.Actions))
	for index := range plan.Actions {
		declaration := &plan.Actions[index]
		canonical := actionLibrary + "." + declaration.Source.Name
		if _, exists := req.Resolver.Action(canonical); exists {
			continue
		}
		name := declaration.Source.Name
		placeholders = append(placeholders, action.New(canonical, func(context.Context, any) (any, error) {
			return nil, xerr.Unavailable(fmt.Sprintf("Go action %q runs only in an executable built with nflow build", name))
		}).Build())
	}
	if len(placeholders) > 0 {
		if err := req.Resolver.Mount(action.Library{Name: actionLibrary, Actions: placeholders}); err != nil {
			return xerr.Internal("@go action materialization failed", err)
		}
	}
	registrar, ok := req.Resolver.(compiler.ContractRegistrar)
	if !ok {
		if compiler.StrictTypesFromContext(req.Ctx) {
			return compiler.SourceError(plan.Actions[0].Source.Position, "@go: resolver cannot preserve typed action contracts")
		}
		return nil
	}
	for name, contract := range plan.Contracts() {
		if err := registrar.RegisterContract(actionLibrary+"."+name, contract); err != nil {
			return compiler.SourceError(plan.ActionPosition(name), "@go action %q: register typed contract: %v", name, err)
		}
	}
	return nil
}

func rejectImportedActions(meta map[string]any, visited map[*compiler.PreparedSource]struct{}) error {
	for _, imported := range compiler.SourceImports(meta) {
		if imported.Source == nil {
			continue
		}
		if _, seen := visited[imported.Source]; seen {
			continue
		}
		visited[imported.Source] = struct{}{}
		childMeta := imported.Source.MetadataReadOnly()
		if actions := ActionsFromMeta(childMeta); len(actions) != 0 {
			return compiler.SourceError(actions[0].Position, "@go actions in included source modules are not supported yet; declare the action in the root .nflow file")
		}
		if err := rejectImportedActions(childMeta, visited); err != nil {
			return err
		}
	}
	return nil
}
