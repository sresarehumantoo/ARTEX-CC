package redact

const setArtex = "builtin.artex"

// Builtins returns the builtin rules in evaluation order. They run before
// user rules; a user rule with a builtin's id replaces it, except in
// builtin.artex.
func Builtins() []Rule {
	return []Rule{
		{
			ID:   "builtin.artex.headers",
			Set:  setArtex,
			In:   []string{string(LocHeader)},
			Keys: []string{"X-Artex-Identity", "X-Artex-Runner-Token", "Proxy-Authorization"},
			Type: "artex",
		},
		{
			ID:   "builtin.artex.cookie",
			Set:  setArtex,
			In:   []string{string(LocCookie)},
			Keys: []string{"artex-session"},
			Type: "artex",
		},
	}
}

// Distinctive reports whether a known secret is unusual enough to mask
// wherever it appears in free text: at least 12 characters, or at least
// KnownMinLength with three of lowercase letters, uppercase letters, digits
// and other characters. Short or single-style values such as "changeme" or
// "admin123" would mask ordinary words and paths.
func Distinctive(s string) bool {
	n := len([]rune(s))
	if n >= 12 {
		return true
	}
	if n < KnownMinLength {
		return false
	}
	var lower, upper, digit, other int
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			lower = 1
		case r >= 'A' && r <= 'Z':
			upper = 1
		case r >= '0' && r <= '9':
			digit = 1
		default:
			other = 1
		}
	}
	return lower+upper+digit+other >= 3
}
