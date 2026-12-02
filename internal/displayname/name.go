package displayname

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ProfileRef is one selectable patient card for label rendering.
type ProfileRef struct {
	FullName  string
	BirthDate string
	PatientID int64
}

// GreetingName returns "Имя Отчество" for known FIO shapes.
// Ambiguous strings yield "" so callers can use a neutral greeting.
func GreetingName(full string) string {
	parts := nameParts(full)
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		if looksLikePatronymic(parts[1]) && !looksLikePatronymic(parts[0]) {
			return joinGivenPatronym(parts[0], parts[1])
		}
		if looksLikePatronymic(parts[0]) || looksLikePatronymic(parts[1]) {
			return ""
		}
		// Typical Medialog "Фамилия Имя" without patronymic.
		return parts[1]
	default:
		// Collect every plausible «Имя Отчество» pair. Compound surnames that
		// themselves look patronymic (e.g. «Де Гуревич Иван Иванович») yield
		// multiple pairs — stay neutral instead of guessing the first match.
		var matches []string
		for i := 1; i < len(parts); i++ {
			if looksLikePatronymic(parts[i]) && !looksLikePatronymic(parts[i-1]) {
				matches = append(matches, joinGivenPatronym(parts[i-1], parts[i]))
			}
		}
		if len(matches) == 1 {
			return matches[0]
		}
		return ""
	}
}

// ProfileLabel returns "ФИО, год" for a selectable profile line.
// Empty name/year fall back to a neutral "Профиль" without revealing a full birth date.
func ProfileLabel(full, birth string) string {
	name := strings.Join(nameParts(full), " ")
	year := birthYear(birth)
	switch {
	case name == "" && year == "":
		return "Профиль"
	case name == "":
		return "Профиль, " + year
	case year == "":
		return name
	default:
		return name + ", " + year
	}
}

// ProfileLabels builds labels for a list and disambiguates collisions
// (same FIO + year) with patient_id, without exposing day/month of birth.
func ProfileLabels(refs []ProfileRef) []string {
	base := make([]string, len(refs))
	counts := make(map[string]int, len(refs))
	for i, r := range refs {
		base[i] = ProfileLabel(r.FullName, r.BirthDate)
		counts[base[i]]++
	}
	out := make([]string, len(refs))
	for i, r := range refs {
		if counts[base[i]] > 1 && r.PatientID > 0 {
			out[i] = fmt.Sprintf("%s · карточка %d", base[i], r.PatientID)
			continue
		}
		out[i] = base[i]
	}
	return out
}

func joinGivenPatronym(given, patronym string) string {
	if patronym != "" && !endsWithPatronym(given, patronym) {
		return given + " " + patronym
	}
	return given
}

func looksLikePatronymic(s string) bool {
	s = foldYo(strings.ToLower(strings.TrimSpace(s)))
	if s == "" {
		return false
	}
	for _, suf := range patronymicSuffixes {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}

var patronymicSuffixes = []string{
	"инична",
	"овна",
	"евна",
	"ична",
	"ычна",
	"ович",
	"евич",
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
	if len(birth) < 4 {
		return ""
	}
	y := birth[:4]
	for _, r := range y {
		if r < '0' || r > '9' {
			return ""
		}
	}
	// Reject accidental use of DD.MM.YYYY as "year".
	if len(birth) >= 10 && birth[4] == '.' {
		return ""
	}
	return y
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
