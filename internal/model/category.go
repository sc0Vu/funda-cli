package model

import "strings"

// NormalizeCategory maps a user-supplied listing category, in English or
// Dutch (huur, koop, nieuwbouw), to rent, buy, newbuild or all. Other
// values are returned in lower case.
func NormalizeCategory(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "huur", "rent":
		return "rent"
	case "koop", "buy":
		return "buy"
	case "nieuwbouw", "newbuild":
		return "newbuild"
	case "all":
		return "all"
	default:
		return strings.ToLower(v)
	}
}
