package model

import (
	"fmt"
	"regexp"
	"strings"
)

var postcodePrefixRE = regexp.MustCompile(`^[1-9][0-9]{0,3}$|^[1-9][0-9]{3}[A-Z]{1,2}$`)

// NormalizePostcode returns a Dutch postcode in canonical storage form:
// upper case without spaces, e.g. "3511 ab" becomes "3511AB".
func NormalizePostcode(value string) string {
	return strings.ToUpper(strings.Join(strings.Fields(value), ""))
}

// FormatPostcode renders a stored postcode for display, e.g. "3511AB" as "3511 AB".
func FormatPostcode(value string) string {
	value = NormalizePostcode(value)
	if len(value) == 6 {
		return value[:4] + " " + value[4:]
	}
	return value
}

// ParsePostcodes parses a comma-separated list of postcode areas. Each entry
// may be a full postcode ("3511 AB"), a prefix: a district ("35"), a 4-digit
// area ("3511") or a partial letter part ("3511A"), or an inclusive range of
// two prefixes of equal length ("1181-1189", "3511AA-3511KZ").
// Ranges are returned as "LO-HI"; see PostcodeRange.
func ParsePostcodes(value string) ([]string, error) {
	var out []string
	for _, part := range strings.Split(value, ",") {
		p := NormalizePostcode(part)
		if p == "" {
			continue
		}
		if lo, hi, ok := strings.Cut(p, "-"); ok {
			if !postcodePrefixRE.MatchString(lo) || !postcodePrefixRE.MatchString(hi) {
				return nil, fmt.Errorf("invalid postcode range %q (use e.g. 1181-1189)", strings.TrimSpace(part))
			}
			if len(lo) != len(hi) {
				return nil, fmt.Errorf("invalid postcode range %q: both ends must have the same form", strings.TrimSpace(part))
			}
			if lo > hi {
				return nil, fmt.Errorf("invalid postcode range %q: start is after end", strings.TrimSpace(part))
			}
			if lo == hi {
				p = lo
			}
			out = append(out, p)
			continue
		}
		if !postcodePrefixRE.MatchString(p) {
			return nil, fmt.Errorf("invalid postcode %q (use e.g. 3511, 3511AB, 35 or 1181-1189)", strings.TrimSpace(part))
		}
		out = append(out, p)
	}
	return out, nil
}

// PostcodeRange splits a normalized area from ParsePostcodes into inclusive
// bounds. A plain prefix returns itself as both bounds.
func PostcodeRange(area string) (lo, hi string) {
	if lo, hi, ok := strings.Cut(area, "-"); ok {
		return lo, hi
	}
	return area, area
}

// MatchPostcode reports whether postcode lies in any of the given areas.
// An empty area list matches everything.
func MatchPostcode(postcode string, areas []string) bool {
	if len(areas) == 0 {
		return true
	}
	postcode = NormalizePostcode(postcode)
	if postcode == "" {
		return false
	}
	for _, a := range areas {
		// Compare the leading part of the postcode with the bounds; equal-length
		// bounds make lexicographic order match numeric/alphabetic order.
		lo, hi := PostcodeRange(a)
		if len(postcode) < len(lo) {
			continue
		}
		if head := postcode[:len(lo)]; head >= lo && head <= hi {
			return true
		}
	}
	return false
}
