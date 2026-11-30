// Package filter builds AIP-160 filter expressions for the API's List
// methods: `resource_name = "projects/web"`, `name = "web"`, `status = OPEN`, `labels.team = "x"`,
// `(uid = "a" OR uid = "b")`. Every user-supplied value goes through Quote,
// so it cannot break out of its string literal.
package filter

import (
	"regexp"
	"strings"
)

// MaxComparisons is the most comparisons the server accepts in one filter.
const MaxComparisons = 100

// Quote renders v as a double-quoted AIP-160 string literal. A backslash
// escapes the next byte, so backslashes and quotes are escaped.
func Quote(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(v) + `"`
}

// Eq builds field = "value", with the value quoted.
func Eq(field, value string) string {
	return field + " = " + Quote(value)
}

var enumRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// Enum builds field = VALUE for an enum, which the grammar reads unquoted.
// value is the unprefixed enum value name, such as OPEN; any other shape is
// quoted so it cannot inject a term.
func Enum(field, value string) string {
	if enumRE.MatchString(value) {
		return field + " = " + value
	}

	return Eq(field, value)
}

var memberRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// Label builds labels.key = "value". A key the grammar cannot spell as a
// bare member, such as app.kubernetes.io/name, is quoted.
func Label(key, value string) string {
	member := key
	if !memberRE.MatchString(key) {
		member = Quote(key)
	}

	return "labels." + member + " = " + Quote(value)
}

// And joins predicates with AND, skipping empty ones.
func And(preds ...string) string {
	out := preds[:0:0]
	for _, p := range preds {
		if p != "" {
			out = append(out, p)
		}
	}

	return strings.Join(out, " AND ")
}

// AnyOf builds a group matching field against any of values:
// (uid = "a" OR uid = "b"). One value needs no parentheses, and none
// gives "". The caller keeps len(values) within MaxComparisons.
func AnyOf(field string, values []string) string {
	terms := make([]string, len(values))
	for i, v := range values {
		terms[i] = Eq(field, v)
	}

	switch len(terms) {
	case 0:
		return ""
	case 1:
		return terms[0]
	}

	return "(" + strings.Join(terms, " OR ") + ")"
}
