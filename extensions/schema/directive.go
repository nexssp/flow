package schema

import (
	"context"
	"fmt"
	"strings"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/flow/internal/identifier"
)

// Directive parses `@schema NAME { ... }` into a Schema appended to
// meta["schemas"]. Duplicate names are a compile error.
var Directive = compiler.Directive{
	Name:        "schema",
	Example:     `@schema Plan { Summary string }`,
	Handler:     handleDirective,
	OpaqueBlock: true,
}

func handleDirective(_ context.Context, req compiler.DirectiveReq) (compiler.DirectiveRes, error) {
	pos := compiler.Position{File: req.File, Line: req.I + 1}
	line := strings.TrimSpace(req.Lines[req.I])
	rawLine := req.Lines[req.I]
	keywordStart := strings.Index(rawLine, "@schema")
	rest := strings.TrimSpace(strings.TrimPrefix(line, "@schema"))

	before, _, ok := strings.Cut(rest, "{")
	if !ok {
		return compiler.DirectiveRes{}, compiler.SourceError(pos,
			"@schema: expected `NAME struct { ... }` or `NAME { ... }`")
	}

	header := strings.TrimSpace(before)
	headerParts := strings.Fields(header)
	if len(headerParts) > 0 && headerParts[len(headerParts)-1] == "struct" {
		header = strings.TrimSpace(strings.TrimSuffix(header, headerParts[len(headerParts)-1]))
	}
	name := strings.TrimSpace(header)

	if name == "" {
		return compiler.DirectiveRes{}, compiler.SourceError(pos, "@schema: name is required before '{'")
	}
	if !identifier.IsValid(name) {
		return compiler.DirectiveRes{}, compiler.SourceError(pos, "@schema: invalid name %q", name)
	}

	openBrace := strings.IndexByte(rawLine, '{')
	nameStart := keywordStart + len("@schema")
	for nameStart < len(rawLine) && (rawLine[nameStart] == ' ' || rawLine[nameStart] == '\t') {
		nameStart++
	}
	if strings.HasPrefix(rawLine[nameStart:], name) {
		keywordSpan := compiler.SourceSpan{Start: req.Offset(req.I, keywordStart), End: req.Offset(req.I, keywordStart+len("@schema"))}
		nameSpan := compiler.SourceSpan{Start: req.Offset(req.I, nameStart), End: req.Offset(req.I, nameStart+len(name))}
		headerSpan := compiler.SourceSpan{Start: keywordSpan.Start, End: req.Offset(req.I, openBrace+1)}
		req.RecordDeclaration(compiler.SourceDeclaration{Kind: "schema", Name: name, KeywordSpan: keywordSpan, NameSpan: nameSpan, Span: headerSpan})
	}

	block, err := req.ReadBlockWithSpans(req.I)
	blockStart := req.Offset(req.I, keywordStart)
	req.RecordBlock(compiler.SourceBlock{
		Kind:       "schema",
		Span:       compiler.SourceSpan{Start: blockStart, End: block.Span.End},
		HeaderSpan: compiler.SourceSpan{Start: blockStart, End: req.Offset(req.I, openBrace+1)},
		BodySpan:   block.BodySpan,
	})
	if err != nil {
		return compiler.DirectiveRes{Next: block.Next}, compiler.SourceError(pos, "@schema %s: %v", name, err)
	}
	body, next := block.Body, block.Next

	existing := SchemasFromMap(req.Out)
	if declareErr := req.DeclareAt("schema", name,
		compiler.SourceSpan{Start: req.Offset(req.I, keywordStart), End: req.Offset(req.I, keywordStart+len("@schema"))},
		compiler.SourceSpan{Start: req.Offset(req.I, nameStart), End: req.Offset(req.I, nameStart+len(name))},
		compiler.SourceSpan{Start: req.Offset(req.I, keywordStart), End: req.Offset(req.I, openBrace+1)}); declareErr != nil {
		return compiler.DirectiveRes{Next: next}, declareErr
	}
	for _, prior := range existing {
		if prior.Name == name {
			return compiler.DirectiveRes{Next: next}, compiler.SourceError(pos, "@schema %s: duplicate declaration", name)
		}
	}
	for _, enum := range EnumsFromMap(req.Out) {
		if enum.Name == name {
			return compiler.DirectiveRes{Next: next}, compiler.SourceError(pos, "@schema %s: name conflicts with an enum", name)
		}
	}

	raw, embedReferences, err := parseAndValidateSchemaFields(block.Entries, body, req, pos, name, req.Out)
	if err != nil {
		return compiler.DirectiveRes{Next: next}, err
	}
	for _, reference := range embedReferences {
		req.RecordReference(reference)
	}

	fields, err := resolveEmbeds(raw, existing, pos, name)
	if err != nil {
		return compiler.DirectiveRes{Next: next}, err
	}
	if err := resolveNestedSchemaTypes(fields, VisibleSchemasFromMeta(req.Out), req.Lines[next:]); err != nil {
		return compiler.DirectiveRes{Next: next}, err
	}

	req.Out["schemas"] = append(existing, Schema{Name: name, Fields: fields})
	return compiler.DirectiveRes{Next: next}, nil
}

func parseAndValidateSchemaFields(entries []compiler.BlockEntry, body []string, req compiler.DirectiveReq, pos compiler.Position, name string, meta map[string]any) ([]Field, []compiler.SourceReference, error) {
	raw, embedReferences, err := parseSchemaEntries(entries, body, req, pos, name)
	if err != nil {
		return nil, nil, err
	}
	if err := validateSchemaValidationTags(raw); err != nil {
		return nil, nil, err
	}
	if err := validateSecretFieldDeclarations(raw); err != nil {
		return nil, nil, wrapSchemaResolutionError(pos, name, err)
	}
	if err := resolveEnumFieldTypes(raw, VisibleEnumsFromMeta(meta)); err != nil {
		return nil, nil, wrapSchemaResolutionError(pos, name, err)
	}
	if err := resolveSchemaSymbols(raw, compiler.SymbolsFromMeta(meta)); err != nil {
		return nil, nil, wrapSchemaResolutionError(pos, name, err)
	}
	if err := validateSchemaValidationTags(raw); err != nil {
		return nil, nil, err
	}
	if err := validateSchemaDefaults(raw); err != nil {
		return nil, nil, wrapSchemaResolutionError(pos, name, err)
	}
	return raw, embedReferences, nil
}

func validateSchemaValidationTags(fields []Field) error {
	for index := range fields {
		if err := validateFieldValidationTag(&fields[index]); err != nil {
			return err
		}
	}
	return nil
}

func validateSecretFieldDeclarations(fields []Field) error {
	for index := range fields {
		field := fields[index]
		if field.Kind != KindSecret {
			continue
		}
		if field.Pointer || field.Slice || field.Map {
			return fmt.Errorf("field %q: secret must be a scalar field", field.Name)
		}
		if _, hasDefault := field.Tags["default"]; hasDefault {
			return fmt.Errorf("field %q: secret fields cannot declare a default", field.Name)
		}
		if rule := field.Tags["validate"]; rule != "" && rule != "required" {
			return fmt.Errorf("field %q: secret fields support only validate:\"required\"", field.Name)
		}
		if field.Tags["enum"] != "" || field.EnumType != "" {
			return fmt.Errorf("field %q: secret fields cannot declare enum values", field.Name)
		}
	}
	return nil
}

func wrapSchemaResolutionError(pos compiler.Position, name string, err error) error {
	if _, positioned := compiler.PositionOf(err); positioned {
		return err
	}
	return compiler.SourceError(pos, "@schema %s: %v", name, err)
}

// resolveNestedSchemaTypes links named @schema types to earlier declarations.
// This preserves declaration ordering while enabling recursive validation for
// both `Child` and `[]Child` fields.
func resolveNestedSchemaTypes(fields []Field, declared []Schema, laterLines []string) error {
	byName := make(map[string]Schema, len(declared))
	for _, schema := range declared {
		byName[schema.Name] = schema
	}
	for index := range fields {
		field := &fields[index]
		if field.Map || field.ElemType == "" || field.EnumType != "" || field.Kind != KindStruct {
			continue
		}
		if nested, ok := byName[field.ElemType]; ok {
			nestedSchema := nested
			field.NestedSchema = &nestedSchema
			continue
		}
		if classifyScalar(field.ElemType) == KindStruct && !hasLaterEnumDeclaration(laterLines, field.ElemType) {
			return compiler.SourceError(field.Position,
				"@schema: field %q references unknown schema type %q", field.Name, field.ElemType)
		}
	}
	return nil
}

func hasLaterEnumDeclaration(lines []string, name string) bool {
	for _, line := range lines {
		parts := strings.Fields(strings.TrimSpace(line))
		if len(parts) >= 2 && parts[0] == "@enum" && parts[1] == name {
			return true
		}
	}
	return false
}

func parseSchemaEntries(entries []compiler.BlockEntry, body []string, req compiler.DirectiveReq, pos compiler.Position, schemaName string) ([]Field, []compiler.SourceReference, error) {
	fields := make([]Field, 0, len(body))
	var references []compiler.SourceReference
	for i, raw := range body {
		field, err := parseSchemaField(raw)
		if err != nil {
			fieldPos := pos
			if i < len(entries) {
				fieldPos = req.PositionAt(entries[i].Span.Start)
			}
			return nil, nil, compiler.SourceError(fieldPos, "@schema %s: %v", schemaName, err)
		}
		if i < len(entries) {
			field.Position = req.PositionAt(entries[i].Span.Start)
		}
		if field.Name == "" && field.Embed == "" {
			continue
		}
		fields = append(fields, *field)
		if field.Embed != "" && i < len(entries) && entries[i].Span.End > entries[i].Span.Start {
			embedOffset := 0
			if strings.HasPrefix(entries[i].Text, "...") {
				embedOffset = len("...")
			}
			span := compiler.SourceSpan{Start: entries[i].Span.Start + embedOffset, End: entries[i].Span.Start + embedOffset + len(field.Embed)}
			references = append(references, compiler.SourceReference{Kind: "schema-embed", Name: field.Embed, Span: span, NameSpan: span, HasName: true, Valid: true})
		}
	}
	return fields, references, nil
}

// resolveEmbeds flattens embedded schemas into the parent field list.
// Embedded schemas must be declared before use (Go-style ordering), so
// transitive cycles are impossible by construction; only self-embed and
// name collisions need explicit checks.
func resolveEmbeds(raw []Field, declared []Schema, pos compiler.Position, schemaName string) ([]Field, error) {
	byName := make(map[string]Schema, len(declared))
	for _, s := range declared {
		byName[s.Name] = s
	}

	out := make([]Field, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	seenJSON := make(map[string]Field, len(raw))
	checkJSONName := func(field Field) error {
		if prior, ok := seenJSON[field.JSONName]; ok {
			return compiler.SourceError(pos,
				"@schema %s: fields %q and %q share JSON name %q", schemaName, prior.Name, field.Name, field.JSONName)
		}
		seenJSON[field.JSONName] = field
		return nil
	}

	for i := range raw {
		f := raw[i]
		if f.Embed == "" {
			if seen[f.Name] {
				return nil, compiler.SourceError(pos, "@schema %s: duplicate field %q", schemaName, f.Name)
			}
			if err := checkJSONName(f); err != nil {
				return nil, err
			}
			seen[f.Name] = true
			out = append(out, f)
			continue
		}

		if f.Embed == schemaName {
			return nil, compiler.SourceError(pos, "@schema %s: cannot embed itself", schemaName)
		}
		src, ok := byName[f.Embed]
		if !ok {
			return nil, compiler.SourceError(pos,
				"@schema %s: embedded schema %q is not declared before this point", schemaName, f.Embed)
		}
		for i := range src.Fields {
			embedded := src.Fields[i]
			if seen[embedded.Name] {
				return nil, compiler.SourceError(pos,
					"@schema %s: field %q collides with an embedded schema field", schemaName, embedded.Name)
			}
			if err := checkJSONName(embedded); err != nil {
				return nil, err
			}
			seen[embedded.Name] = true
			out = append(out, embedded)
		}
	}
	return out, nil
}

// parseSchemaField parses a field line with optional struct tags.
func parseSchemaField(line string) (*Field, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return &Field{}, nil
	}

	var tags map[string]string
	if tagStart := strings.IndexByte(line, '`'); tagStart >= 0 {
		relativeEnd := strings.IndexByte(line[tagStart+1:], '`')
		if relativeEnd < 0 {
			return nil, fmt.Errorf("unclosed tag literal in %q", line)
		}
		tagEnd := tagStart + 1 + relativeEnd
		if trailing := strings.TrimSpace(line[tagEnd+1:]); trailing != "" {
			return nil, fmt.Errorf(
				"unexpected text %q after tag literal; separate multiple fields with commas or put one field per line (for example: @schema Filters { name string `json:\"name\"`, year *int })",
				trailing,
			)
		}
		parsed, err := parseStructTags(line[tagStart+1 : tagEnd])
		if err != nil {
			return nil, err
		}
		tags = parsed
		line = strings.TrimSpace(line[:tagStart])
	}

	parts := strings.Fields(line)
	switch len(parts) {
	case 1:
		embedName := strings.TrimPrefix(parts[0], "...")
		if tags != nil {
			return nil, fmt.Errorf("embedded schema %q must not carry tags", embedName)
		}
		if !identifier.IsValid(embedName) {
			return nil, fmt.Errorf("invalid embed name %q", parts[0])
		}
		return &Field{Embed: embedName}, nil
	case 2:
		name, typeText := parts[0], parts[1]
		required := strings.HasSuffix(name, "!")
		if required {
			name = strings.TrimSuffix(name, "!")
		}
		if !identifier.IsValid(name) {
			return nil, fmt.Errorf("invalid field name %q", name)
		}
		field := &Field{Name: name, Type: typeText, Required: required, Tags: tags}
		classifyFieldType(field)
		if jsonName, ok := tags["json"]; ok {
			field.JSONName = strings.Split(jsonName, ",")[0]
		}
		if field.JSONName == "" {
			field.JSONName = identifier.LowerFirst(name)
		}
		return field, nil
	default:
		if strings.ContainsRune(line, ';') {
			return nil, fmt.Errorf(
				"invalid field syntax %q; @schema separates fields with commas or newlines, not ';' (for example: @schema Filters { year *int, theme *string })",
				line,
			)
		}
		if len(parts) > 2 {
			return nil, fmt.Errorf(
				"expected `Name Type` or `Embed`, got %q; separate multiple fields with commas on one line or put one field per line (for example: @schema Filters { year *int, theme *string })",
				line,
			)
		}
		return nil, fmt.Errorf("expected `Name Type` or `Embed`, got %q", line)
	}
}
