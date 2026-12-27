package projection

// GeneratedExpressionSource prepares a projection body for build-time parsing
// while preserving Flow's object shorthand, spreads, local lets, and dot-path
// syntax. typedInputNames identifies pipeline signature parameters whose
// current-input paths must stay distinct. The returned source is consumed only
// by the Go code generator; it is not compiled or evaluated by an expression VM
// at runtime.
func GeneratedExpressionSource(raw string, lexicalNames map[string]struct{}, typedInputNames ...map[string]struct{}) (string, error) {
	return buildProgramSourceWithScopes(raw, lexicalNames, lexicalNames, typedInputNames...)
}
