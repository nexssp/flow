package runner

import (
	"errors"
	"strings"
	"testing"

	"github.com/nexssp/kernel/xerr"
)

func TestNewGeneratedDiagnosticErrorPreservesAppErrorKind(t *testing.T) {
	generatedErr := newGeneratedDiagnosticError(nil, xerr.NotFound("record missing"), "run")
	if generatedErr == nil {
		t.Fatal("newGeneratedDiagnosticError returned nil for a Kernel AppError")
	}
	if got, want := generatedErr.code, string(xerr.KindNotFound); got != want {
		t.Fatalf("generated diagnostic code = %q, want Kernel kind %q", got, want)
	}
	if detail := formatGeneratedErrorDetail(generatedErr); !strings.Contains(detail, "NotFound: ") {
		t.Fatalf("formatted generated diagnostic = %q, want NotFound code", detail)
	}
	if trace := formatGeneratedErrorTrace(generatedErr); !strings.Contains(trace, "code=NotFound") {
		t.Fatalf("generated diagnostic trace = %q, want code=NotFound", trace)
	}
}

func TestNewGeneratedDiagnosticErrorUsesFallbackForOrdinaryError(t *testing.T) {
	generatedErr := newGeneratedDiagnosticError(nil, errors.New("plain failure"), "run")
	if generatedErr == nil {
		t.Fatal("newGeneratedDiagnosticError returned nil for an ordinary error")
	}
	if got, want := generatedErr.code, "FLOW_ERROR"; got != want {
		t.Fatalf("generated diagnostic code = %q, want fallback %q", got, want)
	}
}
