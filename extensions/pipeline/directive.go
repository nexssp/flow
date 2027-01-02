package pipeline

import (
	"context"
	"strings"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/scope"
)

// Directive parses `@pipeline NAME { ... }` and stores the block body in
// meta["pipelines"][NAME]. Inline or indented header modifiers — `:key` or
// `:key=value`, with optional quoted values — are collected
// into meta["pipeline_modifiers"][NAME] and applied to the compiled
// sub-pipeline during materialization.
//
// Each declared pipeline is mounted on the resolver as `pipeline.<name>`
// (the prefix is added only when the name has no dot), so a pipeline may
// reference another by its canonical name.
//
// `@pipeline name {` with no modifiers is valid and behaves exactly as it
// did before modifiers were supported.
var Directive = compiler.Directive{
	Name:    ID,
	Example: "@pipeline pack:route=\"POST /pack\" {\n  src -> dst\n}",
	Handler: handleDirective,
}

// AppliedModifier is a modifier together with the origin that produced
// it. Pipeline directive handlers build these so `nflow explain` can
// attribute every effective modifier to a pipeline or profile.
type AppliedModifier struct {
	Raw    string
	Source compiler.ModifierSource
	Quoted bool
}

func handleDirective(_ context.Context, req compiler.DirectiveReq) (compiler.DirectiveRes, error) {
	pos := compiler.Position{File: req.File, Line: req.I + 1}
	header, signature, hasSignature, err := parsePipelineDeclarationHeader(req)
	if err != nil {
		return compiler.DirectiveRes{}, err
	}
	name, mods, quoted, next := header.Name, header.Modifiers, header.QuotedModifiers, header.Next
	keywordSpan, nameSpan, headerSpan := header.KeywordSpan, header.NameSpan, header.HeaderSpan

	canonical := name
	if !strings.Contains(canonical, ".") {
		canonical = "pipeline." + canonical
	}

	if !header.HasBrace {
		return compiler.DirectiveRes{Next: next}, compiler.SourceError(pos,
			"@pipeline %q: missing '{' — declare the body as @pipeline %s { ... } and close it with '}' (run `nflow fmt --migrate` to convert legacy @end blocks)", name, name)
	}
	raw, readErr := req.ReadRawBlock(header.BraceLine, header.BraceColumn, header.Next)
	if readErr != nil {
		if readErr.Error() == "unclosed '{'" {
			return compiler.DirectiveRes{Next: raw.Next}, compiler.SourceError(pos,
				"@pipeline %q: unclosed '{' block opened at line %d; add a closing '}'", name, header.BraceLine+1)
		}
		return compiler.DirectiveRes{Next: raw.Next}, compiler.SourceError(pos, "@pipeline %q: %v", name, readErr)
	}
	bodyLines := raw.BodyLines
	next = raw.Next
	req.RecordBlock(compiler.SourceBlock{
		Kind:       ID,
		Span:       compiler.SourceSpan{Start: keywordSpan.Start, End: raw.Span.End},
		HeaderSpan: headerSpan,
		BodySpan:   raw.BodySpan,
	})
	req.RecordDeclaration(compiler.SourceDeclaration{
		Kind: ID, Name: canonical, KeywordSpan: keywordSpan, NameSpan: nameSpan, Span: headerSpan,
	})
	if declareErr := req.DeclareAt(ID, canonical, keywordSpan, nameSpan, headerSpan); declareErr != nil {
		return compiler.DirectiveRes{Next: next}, declareErr
	}

	applied, err := expandProfiles(mods, quoted, req.Out, pos, name)
	if err != nil {
		return compiler.DirectiveRes{Next: next}, err
	}

	pipelines, _ := req.Out["pipelines"].(map[string]string)
	if pipelines == nil {
		pipelines = make(map[string]string)
		req.Out["pipelines"] = pipelines
	}
	pipelines[name] = strings.Join(bodyLines, "\n")
	positions, _ := req.Out["pipeline_declaration_positions"].(map[string]compiler.Position)
	if positions == nil {
		positions = make(map[string]compiler.Position)
	}
	positions[name] = compiler.Position{File: req.File, Line: req.I + 1, Col: 1}
	req.Out["pipeline_declaration_positions"] = positions
	if hasSignature {
		signatures, _ := req.Out[pipelineSignaturesMetaKey].(map[string]pipelineSignature)
		if signatures == nil {
			signatures = make(map[string]pipelineSignature)
			req.Out[pipelineSignaturesMetaKey] = signatures
		}
		signatures[name] = signature
		req.RecordPipelineSignature(sourcePipelineSignature(canonical, signature))
		recordPipelineSignatureReferences(req, signature)
	}

	if len(applied) > 0 {
		pipelineMods, _ := req.Out["pipeline_modifiers"].(map[string][]string)
		if pipelineMods == nil {
			pipelineMods = make(map[string][]string)
			req.Out["pipeline_modifiers"] = pipelineMods
		}
		raw := make([]string, len(applied))
		for i, am := range applied {
			raw[i] = am.Raw
		}
		pipelineMods[name] = raw

		pipelineQuoted, _ := req.Out["pipeline_modifier_quoted"].(map[string][]bool)
		if pipelineQuoted == nil {
			pipelineQuoted = make(map[string][]bool)
			req.Out["pipeline_modifier_quoted"] = pipelineQuoted
		}
		quotedValues := make([]bool, len(applied))
		for i, am := range applied {
			quotedValues[i] = am.Quoted
		}
		pipelineQuoted[name] = quotedValues

		sources, _ := req.Out["pipeline_modifier_sources"].(map[string][]compiler.ModifierSource)
		if sources == nil {
			sources = make(map[string][]compiler.ModifierSource)
			req.Out["pipeline_modifier_sources"] = sources
		}
		srcs := make([]compiler.ModifierSource, len(applied))
		for i, am := range applied {
			srcs[i] = am.Source
		}
		sources[name] = srcs
	}

	return compiler.DirectiveRes{Next: next}, nil
}

func recordPipelineSignatureReferences(req compiler.DirectiveReq, signature pipelineSignature) {
	if signature.input != nil && signature.inputSpan.End > signature.inputSpan.Start {
		req.RecordReference(compiler.SourceReference{
			Kind: "schema", Name: signature.input.name, Modifier: "request-schema",
			Span: signature.inputSpan, NameSpan: signature.inputSpan, ModifierSpan: signature.inputSpan,
			HasName: true, Valid: true,
		})
	}
	if signature.output != nil && signature.outputSpan.End > signature.outputSpan.Start {
		req.RecordReference(compiler.SourceReference{
			Kind: "schema", Name: signature.output.name, Modifier: "response-schema",
			Span: signature.outputSpan, NameSpan: signature.outputSpan, ModifierSpan: signature.outputSpan,
			HasName: true, Valid: true,
		})
	}
}

func sourcePipelineSignature(name string, signature pipelineSignature) compiler.PipelineSignature {
	recorded := compiler.PipelineSignature{Name: name, InputName: signature.inputName}
	if signature.input != nil {
		recorded.Input = compiler.PipelineSchemaSelection{
			Name: signature.input.name, Array: signature.input.array, Strict: signature.input.strict,
		}
	}
	if signature.output != nil {
		recorded.Output = compiler.PipelineSchemaSelection{
			Name: signature.output.name, Array: signature.output.array, Strict: signature.output.strict,
		}
	}
	return recorded
}

// expandProfiles replaces every `:profile=NAME` entry with the profile's
// modifiers, tagging each with its origin. Local modifiers win over
// profile-supplied modifiers on the same name; a profile-supplied name
// wins over an earlier profile-supplied name. The result preserves
// first-seen order.
//
// A reference to an undeclared profile, an unresolved parent, or a
// parent cycle is a compile error, not a silent no-op.
func expandProfiles(mods []string, quoted []bool, meta map[string]any, pos compiler.Position, pipelineName string) ([]AppliedModifier, error) {
	if len(mods) == 0 {
		return nil, nil
	}

	localSource := compiler.ModifierSource{Kind: ID, Label: pipelineName}

	var expanded []AppliedModifier
	index := make(map[string]int)
	add := func(raw string, src compiler.ModifierSource, isQuoted bool) error {
		n := compiler.ModifierName(raw)
		if err := rejectRemovedSchemaBoundaryModifier(pos, pipelineName, n); err != nil {
			return err
		}
		if i, ok := index[n]; ok {
			previous := expanded[i]
			previousIsLocal := previous.Source.Kind == ID
			currentIsLocal := src.Kind == ID
			if currentIsLocal || !previousIsLocal {
				expanded[i] = AppliedModifier{Raw: raw, Source: src, Quoted: isQuoted}
			}
			return nil
		}
		index[n] = len(expanded)
		expanded = append(expanded, AppliedModifier{Raw: raw, Source: src, Quoted: isQuoted})
		return nil
	}

	for i, raw := range mods {
		if compiler.ModifierName(raw) != "profile" {
			if err := add(raw, localSource, quotedAt(quoted, i)); err != nil {
				return nil, compiler.SourceError(pos, "@pipeline: %v", err)
			}
			continue
		}

		value := ""
		if i := strings.IndexByte(raw, '='); i > 0 {
			value = raw[i+1:]
		}
		if value == "" {
			return nil, compiler.SourceError(pos,
				"@pipeline: :profile requires a name (use :profile=NAME)")
		}

		profileMods, profileQuoted, err := scope.ExpandProfileWithQuotes(meta, value)
		if err != nil {
			return nil, compiler.SourceError(pos, "@pipeline: %v", err)
		}
		profileSource := compiler.ModifierSource{Kind: "profile", Label: value}
		for i, pm := range profileMods {
			if err := add(pm, profileSource, quotedAt(profileQuoted, i)); err != nil {
				return nil, compiler.SourceError(pos, "@pipeline: %v", err)
			}
		}
	}
	return expanded, nil
}

func rejectRemovedSchemaBoundaryModifier(position compiler.Position, pipelineName, modifierName string) error {
	switch modifierName {
	case "schema", "in-schema", "out-schema", "request-schema", "response-schema":
		return compiler.SourceError(position,
			"@pipeline %q: :%s boundary modifiers were removed; declare request and response types in the @pipeline signature (for example @pipeline %s(request: Input): Output) or use <Schema>.validate for inline steps",
			pipelineName, modifierName, pipelineName)
	}
	return nil
}

func quotedAt(quoted []bool, index int) bool {
	return index >= 0 && index < len(quoted) && quoted[index]
}

// EndDirective rejects a stray `@end`. Flow-native blocks such as
// @pipeline use '{ ... }'; `@end` only closes opaque foreign blocks such
// as `@go action`, so a stray one gets a migration error naming the rule
// instead of the misleading "unknown macro @end" the fallback would report.
//
// Registered in Bundle().Directives so every top-level `@end` in any
// fixture is a registered directive; the native fixture contract test
// enforces that invariant across every embedded .nflow file.
var EndDirective = compiler.Directive{
	Name:    "end",
	Example: "@pipeline p {\n  ...\n}",
	Handler: handleEnd,
}

func handleEnd(_ context.Context, req compiler.DirectiveReq) (compiler.DirectiveRes, error) {
	return compiler.DirectiveRes{}, compiler.SourceError(
		compiler.Position{File: req.File, Line: req.I + 1},
		"@end closes opaque foreign blocks such as @go action; Flow-native blocks such as @pipeline use '{ ... }' (run `nflow fmt --migrate` to convert legacy @pipeline blocks)")
}
