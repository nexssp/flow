package compiler

import (
	"strings"
	"unicode"
)

// SnakeCase converts identifiers to the snake-case aliases used by Flow's
// expression projection views. Acronym boundaries stay intact, so OrderID
// becomes order_id and SKU becomes sku.
func SnakeCase(name string) string {
	for index := range len(name) {
		current := name[index]
		if current >= 0x80 {
			return snakeCaseUnicode(name)
		}
		if current >= 'A' && current <= 'Z' {
			return snakeCaseASCII(name)
		}
	}
	return name
}

func snakeCaseASCII(name string) string {
	var out strings.Builder
	out.Grow(len(name))
	for index := range len(name) {
		current := name[index]
		if current >= 'A' && current <= 'Z' {
			if index > 0 {
				previous := name[index-1]
				nextIsLowerOrDigit := index+1 < len(name) && (isASCIILower(name[index+1]) || isASCIIDigit(name[index+1]))
				if isASCIILower(previous) || isASCIIDigit(previous) ||
					(previous >= 'A' && previous <= 'Z' && nextIsLowerOrDigit) {
					out.WriteByte('_')
				}
			}
			current += 'a' - 'A'
		}
		out.WriteByte(current)
	}
	return out.String()
}

func isASCIILower(value byte) bool {
	return value >= 'a' && value <= 'z'
}

func isASCIIDigit(value byte) bool {
	return value >= '0' && value <= '9'
}

func snakeCaseUnicode(name string) string {
	runes := []rune(name)
	var out strings.Builder
	for index, current := range runes {
		if unicode.IsUpper(current) && index > 0 {
			previous := runes[index-1]
			nextIsLowerOrDigit := index+1 < len(runes) && (unicode.IsLower(runes[index+1]) || unicode.IsDigit(runes[index+1]))
			if unicode.IsLower(previous) || unicode.IsDigit(previous) || (unicode.IsUpper(previous) && nextIsLowerOrDigit) {
				out.WriteByte('_')
			}
		}
		out.WriteRune(unicode.ToLower(current))
	}
	return out.String()
}
