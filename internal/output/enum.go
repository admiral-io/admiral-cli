package output

import (
	"fmt"
	"strings"
	"unicode"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// TrimEnumPrefix returns the enum value's name. Values are unprefixed, as
// ChangeSet_NO_CHANGES is "NO_CHANGES"; only the zero value carries its type's
// prefix, which is stripped: ChangeSet_STATUS_UNSPECIFIED is "UNSPECIFIED".
//
// An unknown number renders as the number, which keeps it readable instead
// of erasing it.
func TrimEnumPrefix(e protoreflect.Enum) string {
	desc := e.Descriptor()

	value := desc.Values().ByNumber(e.Number())
	if value == nil {
		return fmt.Sprintf("%d", e.Number())
	}

	name := string(value.Name())
	if e.Number() != 0 {
		return name
	}

	return strings.TrimPrefix(name, camelToScreamingSnake(string(desc.Name()))+"_")
}

// FormatEnum renders an enum value as a single CamelCase token, the form
// used for statuses and health: ChangeSet_NO_CHANGES becomes "NoChanges".
// The zero (UNSPECIFIED) value renders as None.
func FormatEnum(e protoreflect.Enum) string {
	if e.Number() == 0 {
		return None
	}

	return screamingSnakeToCamel(TrimEnumPrefix(e))
}

// FormatEnumKebab renders an enum value in lowercase kebab-case, the form
// used for types and kinds so output matches the words users type:
// Credential_SSH_KEY becomes "ssh-key", ChangeSet_OPEN becomes
// "open". The zero (UNSPECIFIED) value renders as None.
func FormatEnumKebab(e protoreflect.Enum) string {
	if e.Number() == 0 {
		return None
	}

	return strings.ToLower(strings.ReplaceAll(TrimEnumPrefix(e), "_", "-"))
}

func screamingSnakeToCamel(s string) string {
	var b strings.Builder

	for _, w := range strings.Split(s, "_") {
		if w == "" {
			continue
		}

		b.WriteString(strings.ToUpper(w[:1]))
		b.WriteString(strings.ToLower(w[1:]))
	}

	return b.String()
}

// camelToScreamingSnake turns "ChangeSetEntryType" into "CHANGE_SET_ENTRY_TYPE".
// Treats every uppercase rune after the first as the start of a new word.
// Acronyms aren't preserved, but proto enum types in this codebase don't use them.
func camelToScreamingSnake(s string) string {
	var b strings.Builder

	for i, r := range s {
		if i > 0 && unicode.IsUpper(r) {
			b.WriteByte('_')
		}

		b.WriteRune(unicode.ToUpper(r))
	}

	return b.String()
}
