package servicefilter

import (
	"strconv"
	"strings"
	"unicode"
)

// Default excluded Medialog appointment kinds (normalized form).
var defaultExcludedNames = []string{
	"проверка карты",
	"заявка в кц",
}

// Filter drops reminders/notices for configured appointment kinds.
type Filter struct {
	names map[string]struct{}
	codes map[string]struct{}
}

// Default returns a filter with built-in «Проверка карты» / «Заявка в КЦ».
func Default() Filter {
	return New(nil, nil)
}

// New builds a filter. Empty names keeps the built-in defaults; pass a non-nil
// empty slice to disable name exclusions. Codes/IDs are optional extras from env.
func New(names, codes []string) Filter {
	f := Filter{
		names: make(map[string]struct{}),
		codes: make(map[string]struct{}),
	}
	if names == nil {
		names = append([]string(nil), defaultExcludedNames...)
	}
	for _, n := range names {
		if key := Normalize(n); key != "" {
			f.names[key] = struct{}{}
		}
	}
	for _, c := range codes {
		if key := Normalize(c); key != "" {
			f.codes[key] = struct{}{}
		}
	}
	return f
}

// ExcludedID is Excluded with a numeric Medialog PL_EXAM_ID / service_id.
func (f Filter) ExcludedID(service string, serviceID int64) bool {
	code := ""
	if serviceID > 0 {
		code = strconv.FormatInt(serviceID, 10)
	}
	return f.Excluded(service, code)
}

// Excluded reports whether service name (and optional numeric/code token) must be skipped.
func (f Filter) Excluded(service string, codeOrID string) bool {
	if key := Normalize(service); key != "" {
		if _, ok := f.names[key]; ok {
			return true
		}
		if _, ok := f.codes[key]; ok {
			return true
		}
	}
	if key := Normalize(codeOrID); key != "" {
		if _, ok := f.codes[key]; ok {
			return true
		}
		if _, ok := f.names[key]; ok {
			return true
		}
	}
	return false
}

// Normalize collapses case, ё/е, punctuation and whitespace for stable matching.
func Normalize(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r == 'ё':
			r = 'е'
			fallthrough
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			prevSpace = false
			b.WriteRune(r)
		case unicode.IsSpace(r) || r == '-' || r == '_' || r == '/' || r == '\\':
			if b.Len() == 0 || prevSpace {
				continue
			}
			prevSpace = true
			b.WriteByte(' ')
		default:
			// Drop punctuation (e.g. «К.Ц.» → «кц») without injecting spaces.
		}
	}
	return strings.TrimSpace(b.String())
}

// ParseCSV splits a comma-separated env list, trimming empties.
func ParseCSV(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
