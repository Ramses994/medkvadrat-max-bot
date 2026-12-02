package storage

import (
	"fmt"
	"strings"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/linkallow"
)

// PurgeInvalidLinks removes pending_selection rows (patient_id <= 0) only.
// Startup uses this instead of env-only purge so dashboard policy sync can extend the allowlist.
func (s *Storage) PurgeInvalidLinks() (int64, error) {
	res, err := s.db.Exec(`DELETE FROM user_links WHERE patient_id <= 0`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PurgeLinksOutsideAllowlist removes user_links not on the allowlist (including pending_selection).
// Returns the number of deleted rows.
func (s *Storage) PurgeLinksOutsideAllowlist(allow linkallow.Set) (int64, error) {
	if allow.All() {
		return 0, nil
	}
	if allow.Empty() {
		res, err := s.db.Exec(`DELETE FROM user_links`)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	allowed := allow.IDs()
	ids := make([]string, 0, len(allowed))
	args := make([]any, 0, len(allowed))
	for _, id := range allowed {
		ids = append(ids, "?")
		args = append(args, id)
	}
	q := fmt.Sprintf(`DELETE FROM user_links WHERE patient_id = 0 OR patient_id NOT IN (%s)`, strings.Join(ids, ","))
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
