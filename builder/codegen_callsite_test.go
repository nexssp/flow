package builder

import (
	"strings"
	"testing"

	"github.com/nexssp/flow/compiler"
)

// TestGeneratedModifierInstructionsCarryCallsite pins the Step 4 (A1)
// contract between codegen and the runner: instructions lowered from an
// atom carry that atom's stable callsite identity ("<pos>|<atom name>",
// the source runner's static step name), and the emitted literal includes
// it verbatim so generated :idempotent derives the same canonical storage
// key as the source runner for the same .nflow source.
func TestGeneratedModifierInstructionsCarryCallsite(t *testing.T) {
	atom := &compiler.Atom{
		Name: "test.effect",
		Pos:  compiler.Position{File: "flow.nflow", Line: 3, Col: 5},
	}
	atom.Modifiers = []string{"idempotent", "retry=2"}
	instructions, err := generatedModifierInstructionsForAtom(atom, nil)
	if err != nil {
		t.Fatalf("generatedModifierInstructionsForAtom: %v", err)
	}
	if len(instructions) != 2 {
		t.Fatalf("instructions = %#v, want idempotent + retry", instructions)
	}
	const wantCallsite = "flow.nflow:3:5|test.effect"
	for _, instruction := range instructions {
		if instruction.Callsite != wantCallsite {
			t.Fatalf("instruction %s callsite = %q, want %q", instruction.Name, instruction.Callsite, wantCallsite)
		}
	}
	expression := generatedModifierInstructionsExpression(instructions)
	if !strings.Contains(expression, `Callsite:"flow.nflow:3:5|test.effect"`) {
		t.Fatalf("emitted literal %q does not carry the callsite", expression)
	}
}

// TestGeneratedPipelineInheritedIdempotentKeepsAtomCallsite pins the
// pipeline-inheritance edge of the callsite contract: a @pipeline-declared
// :idempotent (Inheritable) reaches atoms through inheritedModifiers with
// no callsite of its own. When the atom declares no local :idempotent, the
// merged instruction therefore carries an empty callsite and the runner
// falls back to kernel's key for it — never to another step's identity.
// When the atom DOES declare :idempotent locally, the merge overrides the
// inherited instruction with the atom's own, callsite included.
func TestGeneratedPipelineInheritedIdempotentKeepsAtomCallsite(t *testing.T) {
	definition := generatedPipelineDefinition{
		CanonicalName: "work",
		Modifiers:     []string{"idempotent"},
	}
	pipelineInstructions, err := generatedModifierInstructionsForPipeline(definition, nil)
	if err != nil {
		t.Fatalf("generatedModifierInstructionsForPipeline: %v", err)
	}
	if len(pipelineInstructions) != 1 || pipelineInstructions[0].Name != "idempotent" {
		t.Fatalf("pipeline instructions = %#v, want one idempotent", pipelineInstructions)
	}
	if pipelineInstructions[0].Callsite != "" {
		t.Fatalf("pipeline instruction callsite = %q, want empty (no atom identity at declaration)", pipelineInstructions[0].Callsite)
	}

	// Atom without a local :idempotent: the inherited instruction survives
	// the merge callsite-less, so the runner uses kernel's key fallback.
	merged := generatedMergeModifierInstructions(pipelineInstructions, nil)
	if len(merged) != 1 || merged[0].Callsite != "" {
		t.Fatalf("merged without local = %#v, want inherited idempotent with empty callsite", merged)
	}

	// Atom with a local :idempotent: the local instruction (atom callsite
	// stamped) overrides the inherited one by name.
	atom := &compiler.Atom{
		Name: "test.effect",
		Pos:  compiler.Position{File: "flow.nflow", Line: 7, Col: 1},
	}
	atom.Modifiers = []string{"idempotent"}
	local, err := generatedModifierInstructionsForAtom(atom, nil)
	if err != nil {
		t.Fatalf("generatedModifierInstructionsForAtom: %v", err)
	}
	merged = generatedMergeModifierInstructions(pipelineInstructions, local)
	if len(merged) != 1 {
		t.Fatalf("merged with local = %#v, want exactly one idempotent", merged)
	}
	if merged[0].Callsite != "flow.nflow:7:1|test.effect" {
		t.Fatalf("merged callsite = %q, want the atom's callsite", merged[0].Callsite)
	}
}
