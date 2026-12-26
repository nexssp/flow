package runner_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xerr"

	flowschema "github.com/nexssp/flow/extensions/schema"
	schemaruntime "github.com/nexssp/flow/extensions/schema/runtime"
	"github.com/nexssp/flow/native"
	"github.com/nexssp/flow/runner"
)

func TestGeneratedSchemaValidationMatchesSourceExecution(t *testing.T) {
	source := "@require schema\n@schema Payload {\n" +
		"  Name! string `json:\"name\" default:\"guest\" validate:\"min=2\"`\n" +
		"  Count int64 `json:\"count\" default:\"4\" validate:\"gte=0\"`\n" +
		"  Ratio float32 `json:\"ratio\" default:\"1.5\"`\n" +
		"  Enabled bool `json:\"enabled\" default:\"true\"`\n" +
		"  Data any `json:\"data\" default:\"{\\\"nested\\\":[1,true]}\"`\n" +
		"  Presence! string `json:\"presence\"`\n" +
		"  NonZero string `json:\"non_zero\" validate:\"required\"`\n" +
		"  Optional string `json:\"optional\" validate:\"min=2\"`\n" +
		"}\nPayload.validate"
	const sourceName = "schema-parity.nflow"

	sourceConfig, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	prepared, err := runner.Preflight(t.Context(), sourceConfig, source, sourceName)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), sourceConfig, prepared)
	if err != nil {
		t.Fatalf("CompilePreparedForPrecompiledBuild: %v", err)
	}
	if !compiled.PrecompiledKernelEligible() {
		t.Fatal("schema parity source did not pass precompiled compatibility validation")
	}
	schemas := flowschema.SchemasFromMap(compiled.Meta)
	if len(schemas) != 1 {
		t.Fatalf("compiled schemas = %d, want exactly one", len(schemas))
	}
	descriptor, err := flowschema.RuntimeSchemaForGenerated(schemas[0])
	if err != nil {
		t.Fatalf("RuntimeSchemaForGenerated: %v", err)
	}
	sourceIdentity, sourceHash := compiled.SourceIdentity()
	generatedConfig, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	generated, err := runner.NewGeneratedProgram(sourceIdentity, sourceHash, map[string]any{}, runner.NewGeneratedBoundAction(
		"Payload.validate",
		runner.GeneratedPosition{File: sourceName, Line: 12, Col: 1},
		schemaruntime.NewValidateAction(descriptor),
	), generatedConfig.PipelineWrappers...)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}

	cases := []struct {
		name       string
		payload    map[string]any
		wantError  bool
		wantFields []string
	}{
		{
			name: "absent defaults and presence-only required marker",
			payload: map[string]any{
				"presence": "",
				"non_zero": "present",
			},
		},
		{
			name: "explicit empty zero false and null are retained",
			payload: map[string]any{
				"name":     "Ada",
				"count":    int64(0),
				"ratio":    float32(0),
				"enabled":  false,
				"data":     nil,
				"presence": "",
				"non_zero": "present",
			},
		},
		{
			name: "fractional float64 accepted for integer kind in both runtimes",
			payload: map[string]any{
				"name":     "Ada",
				"count":    float64(4.5),
				"presence": "",
				"non_zero": "present",
			},
		},
		{
			name: "explicit empty value still runs its validator",
			payload: map[string]any{
				"name":     "Ada",
				"presence": "",
				"non_zero": "present",
				"optional": "",
			},
			wantError:  true,
			wantFields: []string{"optional"},
		},
		{
			name: "validator tags use non-zero required semantics",
			payload: map[string]any{
				"name":     "x",
				"count":    int64(-1),
				"presence": "",
				"non_zero": "",
			},
			wantError:  true,
			wantFields: []string{"name", "count", "non_zero"},
		},
		{
			name:       "missing presence marker and validate-required fields",
			payload:    map[string]any{},
			wantError:  true,
			wantFields: []string{"presence", "non_zero"},
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			sourceResult, sourceErr := runner.Execute(t.Context(), sourceConfig, source, sourceName, test.payload)
			generatedResult, generatedErr := runner.ExecuteGeneratedProgram(t.Context(), generatedConfig, generated, test.payload)
			if test.wantError {
				if sourceErr == nil || generatedErr == nil {
					t.Fatalf("source error = %v, generated error = %v; both must fail", sourceErr, generatedErr)
				}
				if !strings.Contains(sourceErr.Error(), sourceName+":12:1") {
					t.Errorf("source validation error lost action position %s:12:1: %v", sourceName, sourceErr)
				}
				var positioned interface {
					GeneratedPosition() runner.GeneratedPosition
				}
				if !errors.As(generatedErr, &positioned) {
					t.Errorf("generated validation error has no source position: %v", generatedErr)
				} else if got, want := positioned.GeneratedPosition(), (runner.GeneratedPosition{File: sourceName, Line: 12, Col: 1}); got != want {
					t.Errorf("generated validation position = %#v, want %#v", got, want)
				}
				sourceDetails := schemaValidationDetails(sourceErr)
				generatedDetails := schemaValidationDetails(generatedErr)
				if !reflect.DeepEqual(sourceDetails, generatedDetails) {
					t.Fatalf("source validation details = %#v, generated = %#v", sourceDetails, generatedDetails)
				}
				fields := make([]string, len(generatedDetails))
				for index, detail := range generatedDetails {
					fields[index] = detail.Field
				}
				if !reflect.DeepEqual(fields, test.wantFields) {
					t.Fatalf("validation error fields = %#v, want %#v", fields, test.wantFields)
				}
				return
			}
			if sourceErr != nil || generatedErr != nil {
				t.Fatalf("source error = %v, generated error = %v; neither should fail", sourceErr, generatedErr)
			}
			sourceJSON := normalizedJSONValue(t, sourceResult.Output)
			generatedJSON := normalizedJSONValue(t, generatedResult.Output)
			if !reflect.DeepEqual(sourceJSON, generatedJSON) {
				t.Fatalf("source output = %#v, generated output = %#v", sourceJSON, generatedJSON)
			}
		})
	}
}

func TestGeneratedNestedSliceSchemaValidationMatchesSourceExecution(t *testing.T) {
	source := "@require schema\n" +
		"@schema InvoiceProduct {\n" +
		"  Name! string `json:\"name\" default:\"standard\" validate:\"required\"`\n" +
		"}\n" +
		"@schema InvoiceLine {\n" +
		"  SKU! string `json:\"sku\" validate:\"required\"`\n" +
		"  Quantity uint16 `json:\"quantity\" default:\"1\" validate:\"gt=0\"`\n" +
		"  Product! InvoiceProduct `json:\"product\"`\n" +
		"}\n" +
		"@schema Invoice {\n" +
		"  InvoiceID! string `json:\"invoice_id\" validate:\"required\"`\n" +
		"  Lines! []InvoiceLine `json:\"lines\" validate:\"min=1,dive,required\"`\n" +
		"}\nInvoice.validate"
	const sourceName = "nested-schema-parity.nflow"
	sourceConfig, err := runner.BuildConfig(native.Bundles())
	if err != nil {
		t.Fatalf("BuildConfig: %v", err)
	}
	prepared, err := runner.Preflight(t.Context(), sourceConfig, source, sourceName)
	if err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	compiled, err := runner.CompilePreparedForPrecompiledBuild(t.Context(), sourceConfig, prepared)
	if err != nil {
		t.Fatalf("CompilePreparedForPrecompiledBuild: %v", err)
	}
	if !compiled.PrecompiledKernelEligible() {
		t.Fatal("nested invoice source did not pass precompiled compatibility validation")
	}
	schemas := flowschema.SchemasFromMap(compiled.Meta)
	var descriptor schemaruntime.Schema
	found := false
	for _, declared := range schemas {
		if declared.Name != "Invoice" {
			continue
		}
		descriptor, err = flowschema.RuntimeSchemaForGenerated(declared)
		if err != nil {
			t.Fatalf("RuntimeSchemaForGenerated: %v", err)
		}
		found = true
		break
	}
	if !found {
		t.Fatalf("compiled metadata does not contain Invoice schema: %#v", schemas)
	}
	beforeAction, _, foundAction := strings.Cut(source, "Invoice.validate")
	if !foundAction {
		t.Fatal("nested-schema source is missing Invoice.validate")
	}
	actionLine := strings.Count(beforeAction, "\n") + 1
	sourceIdentity, sourceHash := compiled.SourceIdentity()
	generatedConfig, err := runner.BuildGeneratedConfig(nil)
	if err != nil {
		t.Fatalf("BuildGeneratedConfig: %v", err)
	}
	generated, err := runner.NewGeneratedProgram(sourceIdentity, sourceHash, map[string]any{}, runner.NewGeneratedBoundAction(
		"Invoice.validate",
		runner.GeneratedPosition{File: sourceName, Line: actionLine, Col: 1},
		schemaruntime.NewValidateAction(descriptor),
	), generatedConfig.PipelineWrappers...)
	if err != nil {
		t.Fatalf("NewGeneratedProgram: %v", err)
	}

	for _, test := range []struct {
		name      string
		payload   map[string]any
		wantError bool
	}{
		{
			name: "nested defaults appear in the normalized output",
			payload: map[string]any{
				"invoice_id": "INV-42",
				"lines":      []any{map[string]any{"sku": "S-1", "product": map[string]any{}}},
			},
		},
		{
			name: "missing nested required field reports indexed path",
			payload: map[string]any{
				"invoice_id": "INV-42",
				"lines":      []any{map[string]any{"product": map[string]any{}}},
			},
			wantError: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			sourceResult, sourceErr := runner.Execute(t.Context(), sourceConfig, source, sourceName, test.payload)
			generatedResult, generatedErr := runner.ExecuteGeneratedProgram(t.Context(), generatedConfig, generated, test.payload)
			if test.wantError {
				if sourceErr == nil || generatedErr == nil {
					t.Fatalf("source error = %v, generated error = %v; both must fail", sourceErr, generatedErr)
				}
				if !strings.Contains(sourceErr.Error(), "lines[0]") || !strings.Contains(generatedErr.Error(), "lines[0]") || !strings.Contains(sourceErr.Error(), "sku") || !strings.Contains(generatedErr.Error(), "sku") {
					t.Fatalf("nested diagnostic mismatch: source=%v generated=%v", sourceErr, generatedErr)
				}
				if sourceDetails, generatedDetails := schemaValidationDetails(sourceErr), schemaValidationDetails(generatedErr); !reflect.DeepEqual(sourceDetails, generatedDetails) {
					t.Fatalf("source validation details = %#v, generated = %#v", sourceDetails, generatedDetails)
				}
				var positioned interface {
					GeneratedPosition() runner.GeneratedPosition
				}
				if !errors.As(generatedErr, &positioned) {
					t.Fatalf("generated validation error has no source position: %v", generatedErr)
				}
				if got, want := positioned.GeneratedPosition(), (runner.GeneratedPosition{File: sourceName, Line: actionLine, Col: 1}); got != want {
					t.Fatalf("generated validation position = %#v, want %#v", got, want)
				}
				return
			}
			if sourceErr != nil || generatedErr != nil {
				t.Fatalf("source error = %v, generated error = %v; neither should fail", sourceErr, generatedErr)
			}
			sourceJSON := normalizedJSONValue(t, sourceResult.Output)
			generatedJSON := normalizedJSONValue(t, generatedResult.Output)
			if !reflect.DeepEqual(sourceJSON, generatedJSON) {
				t.Fatalf("source output = %#v, generated output = %#v", sourceJSON, generatedJSON)
			}
		})
	}
}

func schemaValidationDetails(err error) xerr.ValidationDetails {
	var appErr *xerr.AppError
	if errors.As(err, &appErr) && appErr != nil {
		return appErr.ValidationDetails
	}
	return nil
}

func normalizedJSONValue(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal execution output: %v", err)
	}
	var normalized any
	if err := json.Unmarshal(encoded, &normalized); err != nil {
		t.Fatalf("unmarshal execution output: %v", err)
	}
	return normalized
}
