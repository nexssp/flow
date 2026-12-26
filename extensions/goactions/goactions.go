// Package goactions defines the build-time @go action declaration.
package goactions

import (
	"context"
	"fmt"
	"sort"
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

type localActionAliasMounter interface {
	MountLocalActionAlias(action.AnyAction) error
}

// ActionSource is a Go implementation captured from one @go action block.
type ActionSource = model.ActionSource

// ActionsFromMeta returns a copy of source-defined Go actions in metadata.
func ActionsFromMeta(meta map[string]any) []ActionSource {
	return model.ActionsFromMeta(meta)
}

// HasActionsInSourceGraph reports whether the root or any included source
// declares a Go action.
func HasActionsInSourceGraph(meta map[string]any) bool {
	visited := make(map[*compiler.PreparedSource]struct{})
	var hasActions func(map[string]any) bool
	hasActions = func(sourceMeta map[string]any) bool {
		if len(ActionsFromMeta(sourceMeta)) > 0 {
			return true
		}
		for _, imported := range compiler.SourceImports(sourceMeta) {
			if imported.Source == nil {
				continue
			}
			if _, seen := visited[imported.Source]; seen {
				continue
			}
			visited[imported.Source] = struct{}{}
			if hasActions(imported.Source.MetadataReadOnly()) {
				return true
			}
		}
		return false
	}
	return hasActions(meta)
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
// nflow lint, nflow build, or the cached source-mode harness; in-process runs
// without a generated bundle use an unavailable placeholder.
var Directive = compiler.Directive{
	Name:               "go",
	Example:            "@go action normalizeUser\nfunc NormalizeUser(ctx context.Context, input User) (User, error) { ... }\n@end",
	Handler:            handleDirective,
	OpaqueBlock:        true,
	FindOpaqueBlockEnd: model.FindBlockEnd,
}

func handleDirective(ctx context.Context, req compiler.DirectiveReq) (compiler.DirectiveRes, error) {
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

	bodyLines := req.Lines[req.I+1 : end]
	body := strings.Join(bodyLines, "\n")
	if len(bodyLines) > 100 {
		compiler.EmitCompileWarning(ctx, compiler.CompileWarning{
			Position: position,
			Kind:     "go-action-size",
			Message:  fmt.Sprintf("@go action %q has %d body lines; consider extracting reusable or larger logic into an imported Go package so the Flow remains focused on orchestration", name, len(bodyLines)),
		})
	}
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

type localActionAlias struct {
	action    action.AnyAction
	canonical string
	name      string
	position  compiler.Position
}

func materialize(req compiler.MaterializeReq) error {
	modules, err := codegen.ParseGraph(req.Meta, "")
	if err != nil {
		return err
	}
	if !modulesHaveGoActions(modules) {
		return nil
	}
	moduleNamespace := compiler.SourceNamespaceFromContext(req.Ctx)
	localAliasMounter, canMountLocalAliases := req.Resolver.(localActionAliasMounter)
	placeholders, aliases := pendingActionMounts(req, modules, moduleNamespace, canMountLocalAliases)
	if err := mountPlaceholderLibraries(req.Resolver, placeholders); err != nil {
		return err
	}
	if err := mountLocalActionAliases(localAliasMounter, aliases); err != nil {
		return err
	}
	return registerActionContracts(req, modules, moduleNamespace, canMountLocalAliases)
}

func modulesHaveGoActions(modules []codegen.ModulePlan) bool {
	for index := range modules {
		if len(modules[index].Plan.Actions) > 0 {
			return true
		}
	}
	return false
}

func pendingActionMounts(req compiler.MaterializeReq, modules []codegen.ModulePlan, moduleNamespace string, canMountLocalAliases bool) (map[string][]action.AnyAction, []localActionAlias) {
	placeholders := make(map[string][]action.AnyAction)
	var aliases []localActionAlias
	for moduleIndex := range modules {
		module := &modules[moduleIndex]
		for actionIndex := range module.Plan.Actions {
			declaration := &module.Plan.Actions[actionIndex]
			canonical := qualifiedActionName(module.Namespace, declaration.Source.Name)
			qualified := qualifiedActionName(joinActionNamespace(moduleNamespace, module.Namespace), declaration.Source.Name)
			if qualified != canonical {
				if realAction, exists := req.Resolver.Action(qualified); exists {
					if canMountLocalAliases {
						aliases = append(aliases, localActionAlias{
							action:    action.Dynamic(realAction).Name(canonical).Build(),
							canonical: canonical,
							name:      declaration.Source.Name,
							position:  declaration.Source.Position,
						})
					}
					continue
				}
			}
			if _, exists := req.Resolver.Action(canonical); exists {
				continue
			}
			name := declaration.Source.Name
			placeholders[actionLibraryName(module.Namespace)] = append(placeholders[actionLibraryName(module.Namespace)], action.New(canonical, func(context.Context, any) (any, error) {
				return nil, xerr.Unavailable(fmt.Sprintf("Go action %q runs only in an executable built with nflow build", name))
			}).Build())
		}
	}
	return placeholders, aliases
}

func mountPlaceholderLibraries(resolver compiler.CapabilityResolver, placeholders map[string][]action.AnyAction) error {
	libraryNames := make([]string, 0, len(placeholders))
	for name := range placeholders {
		libraryNames = append(libraryNames, name)
	}
	sort.Strings(libraryNames)
	for _, name := range libraryNames {
		if err := resolver.Mount(action.Library{Name: name, Actions: placeholders[name]}); err != nil {
			return xerr.Internal("@go action materialization failed", err)
		}
	}
	return nil
}

func mountLocalActionAliases(mounter localActionAliasMounter, aliases []localActionAlias) error {
	for _, alias := range aliases {
		if err := mounter.MountLocalActionAlias(alias.action); err != nil {
			return compiler.SourceError(alias.position, "@go action %q: mount local alias %q: %v", alias.name, alias.canonical, err)
		}
	}
	return nil
}

func registerActionContracts(req compiler.MaterializeReq, modules []codegen.ModulePlan, moduleNamespace string, canMountLocalAliases bool) error {
	registrar, ok := req.Resolver.(compiler.ContractRegistrar)
	if !ok {
		if compiler.StrictTypesFromContext(req.Ctx) {
			return compiler.SourceError(firstActionPosition(modules), "@go: resolver cannot preserve typed action contracts")
		}
		return nil
	}
	for moduleIndex := range modules {
		module := &modules[moduleIndex]
		for name, contract := range module.Plan.Contracts() {
			contractName := contract.Name
			canonical := qualifiedActionName(module.Namespace, name)
			qualified := qualifiedActionName(joinActionNamespace(moduleNamespace, module.Namespace), name)
			if qualified != canonical {
				if _, exists := req.Resolver.Action(qualified); exists {
					if canMountLocalAliases {
						contractName = canonical
					} else {
						contractName = qualified
					}
				}
			}
			contract.Name = contractName
			if err := registrar.RegisterContract(contractName, contract); err != nil {
				return compiler.SourceError(module.Plan.ActionPosition(name), "@go action %q: register typed contract: %v", contractName, err)
			}
		}
	}
	return nil
}

func actionLibraryName(namespace string) string {
	if namespace == "" {
		return actionLibrary
	}
	return namespace + "." + actionLibrary
}

func qualifiedActionName(namespace, name string) string {
	return actionLibraryName(namespace) + "." + name
}

func joinActionNamespace(parent, child string) string {
	if parent == "" {
		return child
	}
	if child == "" {
		return parent
	}
	return parent + "." + child
}

func firstActionPosition(modules []codegen.ModulePlan) compiler.Position {
	for index := range modules {
		if len(modules[index].Plan.Actions) > 0 {
			return modules[index].Plan.Actions[0].Source.Position
		}
	}
	return compiler.Position{}
}
