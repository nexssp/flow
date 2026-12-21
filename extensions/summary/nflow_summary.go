package summary

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"

	flowcompiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/extensions/macros"
	"github.com/nexssp/flow/native"
)

const maxNFlowMacroSummaryDepth = 16

type flowSummaryToolset struct {
	directives *flowcompiler.DirectiveTable
	operators  *flowcompiler.OperatorTable
	primaries  []flowcompiler.PrimaryExtension
	options    []flowcompiler.CompileOption
}

var (
	flowSummaryToolsOnce sync.Once
	flowSummaryTools     flowSummaryToolset
)

// nflowSummary returns the structural summary and the number of local pipelines,
// which are NFlow's callable units. Signature-only packing uses this instead of
// source-snippet extraction so NFlow files are summarized rather than copied.
//
//nolint:gocyclo // keep the summary's cancellation-aware structural traversal together.
func nflowSummary(ctx context.Context, source []byte, name, profile string, includeComments bool) (summary []byte, pipelines int, summaryErr error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	tools := getFlowSummaryTools()
	prepared, err := flowcompiler.PrepareSource(ctx, tools.directives, string(source), name, tools.options...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, 0, ctxErr
		}
		return []byte(fmt.Sprintf("NFlow structure (%s)\nsummary unavailable: %s\n", nflowSummaryLabel(profile), err)), 0, nil
	}

	var out strings.Builder
	fmt.Fprintf(&out, "NFlow structure (%s)\n", nflowSummaryLabel(profile))
	index := prepared.SourceIndex()

	var declarations []flowcompiler.SourceDeclaration
	for _, declaration := range index.Declarations {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if declaration.Kind == "pipeline" || declaration.Kind == "include" || declaration.Kind == "macro" {
			continue
		}
		declarations = append(declarations, declaration)
	}
	if len(declarations) > 0 {
		out.WriteString("declarations:\n")
		for _, declaration := range declarations {
			if includeComments {
				writeNFlowDocComments(&out, source, declaration.KeywordSpan.Start, "  ")
			}
			fmt.Fprintf(&out, "  - @%s %s\n", declaration.Kind, declaration.Name)
		}
	}

	includes := make([]string, 0, len(index.Imports))
	for _, imported := range index.Imports {
		includes = append(includes, imported.Namespace)
	}
	writeSummarySection(&out, "includes", includes)

	var macroSummaries []nflowMacroSummary
	collectNFlowMacros(prepared, "", 0, includeComments, &macroSummaries)
	writeNFlowMacroSection(&out, macroSummaries)

	signatures := make(map[string]flowcompiler.PipelineSignature)
	for _, signature := range prepared.PipelineSignatures() {
		signatures[signature.Name] = signature
	}
	pipelinesWritten := false
	pipelineCount := 0
	for _, block := range index.Blocks {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if block.Kind != "pipeline" {
			continue
		}
		pipelineCount++
		name := pipelineNameAt(index.Declarations, block.HeaderSpan.Start)
		label := "@pipeline " + strings.TrimPrefix(name, "pipeline.")
		if signature, ok := signatures[name]; ok {
			label = formatPipelineSignature(signature)
		}
		if !pipelinesWritten {
			out.WriteString("pipelines:\n")
			pipelinesWritten = true
		}
		if includeComments {
			writeNFlowDocComments(&out, source, block.HeaderSpan.Start, "  ")
		}
		fmt.Fprintf(&out, "  %s\n", label)
		if block.BodySpan.Start < 0 || block.BodySpan.End < block.BodySpan.Start || block.BodySpan.End > len(source) {
			out.WriteString("    actions: unavailable (invalid Flow source span)\n")
			continue
		}
		body := string(source[block.BodySpan.Start:block.BodySpan.End])
		expression, parseErr := parseNFlowExpression(ctx, tools, prepared, body)
		if parseErr != nil {
			fmt.Fprintf(&out, "    actions: unavailable (%s)\n", parseErr)
			continue
		}
		actions := flowcompiler.AtomNames(expression)
		if len(actions) == 0 {
			out.WriteString("    actions: none\n")
			continue
		}
		fmt.Fprintf(&out, "    actions: %s\n", strings.Join(actions, ", "))
	}

	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	return []byte(out.String()), pipelineCount, nil
}

func nflowSummaryLabel(profile string) string {
	if label := strings.TrimSpace(profile); label != "" {
		return label
	}
	return "signatures"
}

func getFlowSummaryTools() flowSummaryToolset {
	flowSummaryToolsOnce.Do(func() {
		bundles := native.Bundles()
		var directives []flowcompiler.Directive
		var operators []flowcompiler.Operator
		var primaries []flowcompiler.PrimaryExtension
		var preprocess []flowcompiler.OnPreprocessFunc
		for i := range bundles {
			bundle := &bundles[i]
			directives = append(directives, bundle.Directives...)
			operators = append(operators, bundle.Operators...)
			primaries = append(primaries, bundle.Primaries...)
			if bundle.OnPreprocess != nil {
				preprocess = append(preprocess, bundle.OnPreprocess)
			}
		}
		flowSummaryTools = flowSummaryToolset{
			directives: flowcompiler.NewDirectiveTable(directives...),
			operators:  flowcompiler.NewOperatorTable(operators...),
			primaries:  primaries,
			options:    []flowcompiler.CompileOption{flowcompiler.WithOnPreprocess(preprocess...)},
		}
	})
	return flowSummaryTools
}

func parseNFlowExpression(ctx context.Context, tools flowSummaryToolset, prepared *flowcompiler.PreparedSource, source string) (flowcompiler.Expr, error) {
	primaries := append([]flowcompiler.PrimaryExtension(nil), tools.primaries...)
	primaries = append(primaries, prepared.Contributions().Primaries...)
	parser := flowcompiler.NewParserWithPrimaries(
		ctx,
		tools.operators,
		flowcompiler.NewPrimaryExtensionTable(primaries...),
		source,
	)
	return parser.Parse()
}

func pipelineNameAt(declarations []flowcompiler.SourceDeclaration, offset int) string {
	for _, declaration := range declarations {
		if declaration.Kind == "pipeline" && declaration.KeywordSpan.Start == offset {
			return declaration.Name
		}
	}
	return "<unknown>"
}

func formatPipelineSignature(signature flowcompiler.PipelineSignature) string {
	name := strings.TrimPrefix(signature.Name, "pipeline.")
	var inputs []string
	if signature.InputName != "" || signature.Input.Name != "" {
		input := formatPipelineSelection(signature.Input)
		if signature.InputName != "" {
			input = signature.InputName + ": " + input
		}
		inputs = append(inputs, input)
	}
	label := "@pipeline " + name + "(" + strings.Join(inputs, ", ") + ")"
	if signature.Output.Name != "" {
		label += ": " + formatPipelineSelection(signature.Output)
	}
	return label
}

func formatPipelineSelection(selection flowcompiler.PipelineSchemaSelection) string {
	var out strings.Builder
	if selection.Strict {
		out.WriteByte('!')
	}
	if selection.Array {
		out.WriteString("[]")
	}
	out.WriteString(selection.Name)
	return out.String()
}

type nflowMacroSummary struct {
	label    string
	comments []string
}

func collectNFlowMacros(prepared *flowcompiler.PreparedSource, namespace string, depth int, includeComments bool, summaries *[]nflowMacroSummary) {
	if prepared == nil || depth > maxNFlowMacroSummaryDepth {
		return
	}
	metadata := prepared.Metadata()
	declarations, _ := metadata[macros.DeclarationKey].([]macros.Declaration)
	source := []byte(prepared.SourceText())
	index := prepared.SourceIndex()
	for _, declaration := range declarations {
		name := namespace + declaration.Name
		var comments []string
		if includeComments {
			for _, indexed := range index.Declarations {
				if indexed.Kind == "macro" && indexed.Name == declaration.Name {
					comments = leadingNFlowDocComments(source, indexed.KeywordSpan.Start)
					break
				}
			}
		}
		*summaries = append(*summaries, nflowMacroSummary{
			label:    "@macro " + name + "(" + strings.Join(declaration.Params, ", ") + ")",
			comments: comments,
		})
	}
	for _, imported := range index.Imports {
		collectNFlowMacros(imported.Source, namespace+imported.Namespace+".", depth+1, includeComments, summaries)
	}
}

func writeNFlowMacroSection(out *strings.Builder, summaries []nflowMacroSummary) {
	if len(summaries) == 0 {
		return
	}
	out.WriteString("macros:\n")
	for _, summary := range summaries {
		writeNFlowDocCommentLines(out, summary.comments, "  ")
		fmt.Fprintf(out, "  - %s\n", summary.label)
	}
}

func writeNFlowDocComments(out *strings.Builder, source []byte, offset int, indent string) {
	writeNFlowDocCommentLines(out, leadingNFlowDocComments(source, offset), indent)
}

func writeNFlowDocCommentLines(out *strings.Builder, comments []string, indent string) {
	for _, comment := range comments {
		fmt.Fprintf(out, "%s%s\n", indent, comment)
	}
}

func leadingNFlowDocComments(source []byte, offset int) []string {
	if offset < 0 || offset > len(source) {
		return nil
	}
	lineStart := bytes.LastIndexByte(source[:offset], '\n') + 1
	if strings.TrimSpace(string(source[lineStart:offset])) != "" {
		return nil
	}

	cursor := lineStart
	var reversed []string
	insideBlock := false
	skippedBlank := false
	for cursor > 0 {
		lineEnd := cursor
		if source[lineEnd-1] == '\n' {
			lineEnd--
		}
		if lineEnd > 0 && source[lineEnd-1] == '\r' {
			lineEnd--
		}
		previousStart := bytes.LastIndexByte(source[:lineEnd], '\n') + 1
		line := strings.TrimSpace(string(source[previousStart:lineEnd]))
		if line == "" {
			if insideBlock {
				reversed = append(reversed, "")
				cursor = previousStart
				continue
			}
			if len(reversed) == 0 && !skippedBlank {
				skippedBlank = true
				cursor = previousStart
				continue
			}
			break
		}

		comment := false
		switch {
		case insideBlock:
			comment = true
			if strings.HasPrefix(line, "/*") {
				insideBlock = false
			}
		case strings.HasPrefix(line, "#"), strings.HasPrefix(line, "//"):
			comment = true
		case strings.HasPrefix(line, "/*"):
			comment = true
			insideBlock = !strings.Contains(line[2:], "*/")
		case strings.HasPrefix(line, "*/"), strings.HasPrefix(line, "*") && strings.HasSuffix(line, "*/"):
			comment = true
			insideBlock = true
		}
		if !comment {
			break
		}
		reversed = append(reversed, line)
		cursor = previousStart
	}

	comments := make([]string, len(reversed))
	for i := range reversed {
		comments[len(reversed)-1-i] = reversed[i]
	}
	return comments
}

func writeSummarySection(out *strings.Builder, title string, entries []string) {
	if len(entries) == 0 {
		return
	}
	fmt.Fprintf(out, "%s:\n", title)
	for _, entry := range entries {
		fmt.Fprintf(out, "  - %s\n", entry)
	}
}
