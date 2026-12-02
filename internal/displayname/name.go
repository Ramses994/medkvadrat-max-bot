package displayname

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// GreetingName returns "Имя Отчество" for a Medialog-style "Фамилия Имя Отчество".
// Missing parts are skipped. If only one token is present, it is returned as-is.
func GreetingName(full string) string {
	parts := nameParts(full)
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[1]
	default:
		given := parts[1]
		patronym := parts[2]
		if patronym != "" && !endsWithPatronym(given, patronym) {
			return given + " " + patronym
		}
		return given
	}
}

// ProfileLabel returns a selectable profile line: full FIO and birth year.
// Example: "Иванов Иван Иванович, 1986". Year is omitted when birth is empty.
func ProfileLabel(full, birth string) string {
	name := strings.Join(nameParts(full), " ")
	year := birthYear(birth)
	if name == "" {
		return year
	}
	if year == "" {
		return name
	}
	return name + ", " + year
}

func nameParts(full string) []string {
	fields := strings.Fields(strings.TrimSpace(full))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = collapseSpaces(f)
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func birthYear(birth string) string {
	birth = strings.TrimSpace(birth)
	if len(birth) >= 4 {
		y := birth[:4]
		for _, r := range y {
			if r < '0' || r > '9' {
				return ""
			}
		}
		return y
	}
	return ""
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func endsWithPatronym(prenom, patronyme string) bool {
	if prenom == "" || patronyme == "" {
		return false
	}
	p := foldYo(strings.ToLower(prenom))
	pat := foldYo(strings.ToLower(patronyme))
	if !strings.HasSuffix(p, pat) {
		return false
	}
	rest := p[:len(p)-len(pat)]
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(rest)
	return unicode.IsSpace(r)
}

func foldYo(s string) string {
	return strings.ReplaceAll(s, "ё", "е")
}
