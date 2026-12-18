package storage

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	// Pure-Go SQLite: не требует CGO, собирается в статический бинарник для Alpine.
	_ "modernc.org/sqlite"
)

// UserLink — одна запись: MAX-пользователь привязан к пациенту Medialog.
type UserLink struct {
	UserID     int64  // user_id из MAX
	PatientID  int64  // PATIENTS_ID из Medialog
	Phone      string // нормализованный, например "79991234567"
	FullName   string // кэшируем, чтобы приветствовать по имени без лишнего хождения в gateway
	CreatedAt  time.Time
	BoundAtNS  int64  // monotonic bind generation (Unix nano); bumped on every confirm/rebind
	VerifiedAt string // set only after a MAX contact confirms the phone; empty means unverified
}

func (u *UserLink) Verified() bool {
	return u != nil && u.PatientID > 0 && strings.TrimSpace(u.VerifiedAt) != ""
}

type Storage struct {
	db           *sql.DB
	expireFail   error
	omitRevision bool
	birthFail    error
}

func New(path string) (*Storage, error) {
	// Создаём директорию под файл БД, если её ещё нет
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, fmt.Errorf("создание директории %s: %w", dir, err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("sql.Open: %w", err)
	}

	// modernc.org/sqlite не любит много параллельных write-соединений
	db.SetMaxOpenConns(1)

	schema := `
	CREATE TABLE IF NOT EXISTS user_links (
		user_id    INTEGER PRIMARY KEY,
		patient_id INTEGER NOT NULL,
		phone      TEXT NOT NULL,
		full_name  TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_user_links_patient ON user_links(patient_id);

	CREATE TABLE IF NOT EXISTS reminder_log (
		planning_id INTEGER NOT NULL,
		kind        TEXT    NOT NULL,
		user_id     INTEGER NOT NULL DEFAULT 0,
		sent_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (planning_id, kind, user_id)
	);

	CREATE TABLE IF NOT EXISTS kv (
		k TEXT PRIMARY KEY,
		v TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS notice_outbox (
		planning_id INTEGER NOT NULL,
		patient_id INTEGER NOT NULL,
		user_id INTEGER NOT NULL,
		branch_id INTEGER NOT NULL DEFAULT 0,
		branch_code TEXT NOT NULL DEFAULT '',
		doctor_name TEXT NOT NULL DEFAULT '',
		service TEXT NOT NULL DEFAULT '',
		date_consultation TEXT NOT NULL DEFAULT '',
		messenger_notify INTEGER,
		no_sms_notify INTEGER NOT NULL DEFAULT 0,
		is_waitlist INTEGER NOT NULL DEFAULT 0,
		appt_version TEXT NOT NULL DEFAULT '',
		drop_reason TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT '',
		attempts INTEGER NOT NULL DEFAULT 0,
		next_try_at DATETIME NOT NULL,
		status TEXT NOT NULL,
		PRIMARY KEY (planning_id, user_id)
	);
	CREATE INDEX IF NOT EXISTS idx_notice_outbox_pending ON notice_outbox(status, next_try_at);

	CREATE TABLE IF NOT EXISTS pending_choices (
		user_id INTEGER PRIMARY KEY,
		phone TEXT NOT NULL,
		patient_ids TEXT NOT NULL,
		created_at TEXT NOT NULL,
		step TEXT NOT NULL DEFAULT 'choose',
		selected_id INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS birth_checks (
		user_id INTEGER PRIMARY KEY,
		failures INTEGER NOT NULL DEFAULT 0,
		blocked_until TEXT NOT NULL DEFAULT '',
		first_failure_at TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS consent_prompts (
		nonce TEXT PRIMARY KEY,
		user_id INTEGER NOT NULL,
		patient_id INTEGER NOT NULL,
		kind TEXT NOT NULL,
		text_version TEXT NOT NULL,
		created_at TEXT NOT NULL,
		used_at TEXT,
		revision INTEGER
	);
	`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("создание схемы: %w", err)
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateNoticeOutboxCompositePK(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("миграция notice_outbox pk: %w", err)
	}
	if err := migrateReminderLogUserPK(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("миграция reminder_log pk: %w", err)
	}
	if err := backfillBoundAtNS(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_user_links_phone_verified ON user_links(phone, verified_at)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("индекс user_links phone: %w", err)
	}
	if err := checkRequiredColumns(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &Storage{db: db}, nil
}

type columnMigration struct {
	table, column, ddl string
}

var columnMigrations = []columnMigration{
	{"notice_outbox", "is_waitlist", "INTEGER NOT NULL DEFAULT 0"},
	{"notice_outbox", "appt_version", "TEXT NOT NULL DEFAULT ''"},
	{"notice_outbox", "drop_reason", "TEXT NOT NULL DEFAULT ''"},
	{"notice_outbox", "created_at", "DATETIME NOT NULL DEFAULT ''"},
	{"user_links", "verified_at", "TEXT"},
	{"user_links", "bound_at_ns", "INTEGER NOT NULL DEFAULT 0"},
	{"pending_choices", "step", "TEXT NOT NULL DEFAULT 'choose'"},
	{"pending_choices", "selected_id", "INTEGER NOT NULL DEFAULT 0"},
	{"consent_prompts", "revision", "INTEGER"},
	{"birth_checks", "first_failure_at", "TEXT NOT NULL DEFAULT ''"},
}

// requiredColumns back the linking and consent restrictions; without them the bot must not start.
var requiredColumns = []struct {
	table   string
	columns []string
}{
	{"user_links", []string{"user_id", "patient_id", "phone", "verified_at", "bound_at_ns"}},
	{"pending_choices", []string{"user_id", "phone", "patient_ids", "created_at", "step", "selected_id"}},
	{"birth_checks", []string{"user_id", "failures", "blocked_until", "first_failure_at"}},
	{"consent_prompts", []string{"nonce", "user_id", "patient_id", "kind", "text_version", "created_at", "used_at", "revision"}},
}

func migrate(db *sql.DB) error {
	for _, m := range columnMigrations {
		cols, err := tableColumns(db, m.table)
		if err != nil {
			return fmt.Errorf("миграция %s.%s: %w", m.table, m.column, err)
		}
		if cols[m.column] {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, m.table, m.column, m.ddl)); err != nil {
			return fmt.Errorf("миграция %s.%s: %w", m.table, m.column, err)
		}
	}
	return nil
}

func backfillBoundAtNS(db *sql.DB) error {
	rows, err := db.Query(`SELECT user_id, created_at FROM user_links WHERE bound_at_ns = 0 OR bound_at_ns IS NULL`)
	if err != nil {
		return fmt.Errorf("backfill bound_at_ns: %w", err)
	}
	defer rows.Close()
	type row struct {
		userID int64
		ns     int64
	}
	var pending []row
	for rows.Next() {
		var userID int64
		var created time.Time
		if err := rows.Scan(&userID, &created); err != nil {
			return fmt.Errorf("backfill bound_at_ns scan: %w", err)
		}
		ns := created.UTC().UnixNano()
		if ns <= 0 {
			ns = 1
		}
		pending = append(pending, row{userID: userID, ns: ns})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range pending {
		if _, err := db.Exec(`UPDATE user_links SET bound_at_ns = ? WHERE user_id = ? AND (bound_at_ns = 0 OR bound_at_ns IS NULL)`, p.ns, p.userID); err != nil {
			return fmt.Errorf("backfill bound_at_ns update: %w", err)
		}
	}
	return nil
}

func checkRequiredColumns(db *sql.DB) error {
	for _, r := range requiredColumns {
		cols, err := tableColumns(db, r.table)
		if err != nil {
			return fmt.Errorf("проверка схемы %s: %w", r.table, err)
		}
		for _, c := range r.columns {
			if !cols[c] {
				return fmt.Errorf("в таблице %s нет колонки %s: запуск остановлен, иначе ограничения не работают", r.table, c)
			}
		}
	}
	return nil
}

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func (s *Storage) Close() error {
	return s.db.Close()
}

// VerifiedByPhone returns the newest confirmed link for phone whose patient_id is in allowed.
// Policy when several confirmed MAX accounts share a phone: ORDER BY verified_at DESC, user_id DESC
// (stable tie-breaker on equal verified_at). Returns nil, nil if none match.
func (s *Storage) VerifiedByPhone(phone string, allowedPatientIDs []int64) (*UserLink, error) {
	links, err := s.VerifiedLinksByPhone(phone, allowedPatientIDs)
	if err != nil || len(links) == 0 {
		return nil, err
	}
	return &links[0], nil
}

// VerifiedLinksByPhone returns every confirmed link for phone whose patient_id is in allowed,
// newest first (verified_at DESC, user_id DESC). Empty slice when none match.
func (s *Storage) VerifiedLinksByPhone(phone string, allowedPatientIDs []int64) ([]UserLink, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" || len(allowedPatientIDs) == 0 {
		return nil, nil
	}
	allowed := make([]int64, 0, len(allowedPatientIDs))
	seen := map[int64]struct{}{}
	for _, id := range allowedPatientIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		allowed = append(allowed, id)
	}
	if len(allowed) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(allowed))
	args := make([]any, 0, 1+len(allowed))
	args = append(args, phone)
	for i, id := range allowed {
		placeholders[i] = "?"
		args = append(args, id)
	}
	q := `
		SELECT user_id, patient_id, phone, full_name, created_at, bound_at_ns, verified_at
		FROM user_links
		WHERE phone = ? AND patient_id > 0 AND verified_at IS NOT NULL AND verified_at != ''
		  AND patient_id IN (` + strings.Join(placeholders, ",") + `)
		ORDER BY verified_at DESC, user_id DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UserLink
	for rows.Next() {
		var u UserLink
		var verified sql.NullString
		if err := rows.Scan(&u.UserID, &u.PatientID, &u.Phone, &u.FullName, &u.CreatedAt, &u.BoundAtNS, &verified); err != nil {
			return nil, err
		}
		if verified.Valid {
			u.VerifiedAt = verified.String
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// GetByUserID — вернёт nil, nil если связки нет (важно: не ошибка).
func (s *Storage) GetByUserID(userID int64) (*UserLink, error) {
	row := s.db.QueryRow(`
		SELECT user_id, patient_id, phone, full_name, created_at, bound_at_ns, verified_at
		FROM user_links WHERE user_id = ?`, userID)

	var u UserLink
	var verified sql.NullString
	err := row.Scan(&u.UserID, &u.PatientID, &u.Phone, &u.FullName, &u.CreatedAt, &u.BoundAtNS, &verified)
	if err == nil && verified.Valid {
		u.VerifiedAt = verified.String
	}
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// Link — upsert: при повторной привязке того же user_id перезаписываем.
func (s *Storage) Link(userID, patientID int64, phone, fullName string) error {
	return s.linkAt(userID, patientID, phone, fullName, "", time.Now().UTC())
}

// LinkVerified records a phone confirmed by a MAX contact.
func (s *Storage) LinkVerified(userID, patientID int64, phone, fullName string, at time.Time) error {
	if at.IsZero() {
		at = time.Now().UTC()
	} else {
		at = at.UTC()
	}
	return s.linkAt(userID, patientID, phone, fullName, at.Format(time.RFC3339Nano), at)
}

func (s *Storage) linkAt(userID, patientID int64, phone, fullName, verifiedAt string, at time.Time) error {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	boundNS := at.UnixNano()
	if boundNS <= 0 {
		boundNS = 1
	}
	created := at.Format(time.RFC3339Nano)
	_, err := s.db.Exec(`
		INSERT INTO user_links (user_id, patient_id, phone, full_name, created_at, bound_at_ns, verified_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			patient_id = excluded.patient_id,
			phone = excluded.phone,
			full_name = excluded.full_name,
			created_at = excluded.created_at,
			bound_at_ns = excluded.bound_at_ns,
			verified_at = excluded.verified_at`,
		userID, patientID, phone, fullName, created, boundNS, nullIfEmpty(verifiedAt))
	return err
}

func nullIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

// Unlink — на будущее: команда /logout, смена профиля и т.п.
func (s *Storage) Unlink(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM user_links WHERE user_id = ?`, userID)
	return err
}

// UnlinkRevokedBefore atomically deletes links for patient_id bound strictly before revokedAt.
// A newer rebind (higher bound_at_ns) is preserved.
func (s *Storage) UnlinkRevokedBefore(patientID int64, revokedAt time.Time) (int64, error) {
	if patientID <= 0 || revokedAt.IsZero() {
		return 0, nil
	}
	res, err := s.db.Exec(`
		DELETE FROM user_links
		WHERE patient_id = ?
		  AND bound_at_ns > 0
		  AND bound_at_ns < ?`, patientID, revokedAt.UTC().UnixNano())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// IsLinked reports whether this MAX user is currently bound to this patient.
func (s *Storage) IsLinked(userID, patientID int64) (bool, error) {
	if userID <= 0 || patientID <= 0 {
		return false, nil
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(1) FROM user_links WHERE user_id = ? AND patient_id = ? AND verified_at IS NOT NULL AND verified_at != ''`, userID, patientID).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// AllLinksByPatientID returns every user_links row for a patient (verified or pending).
func (s *Storage) AllLinksByPatientID(patientID int64) ([]UserLink, error) {
	if patientID <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`
		SELECT user_id, patient_id, phone, full_name, created_at, bound_at_ns, verified_at
		FROM user_links WHERE patient_id = ?`, patientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UserLink
	for rows.Next() {
		var u UserLink
		var verified sql.NullString
		if err := rows.Scan(&u.UserID, &u.PatientID, &u.Phone, &u.FullName, &u.CreatedAt, &u.BoundAtNS, &verified); err != nil {
			return nil, err
		}
		if verified.Valid {
			u.VerifiedAt = verified.String
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UsersByPatientID returns all MAX users linked to a Medialog patient (family accounts).
func (s *Storage) UsersByPatientID(patientID int64) ([]UserLink, error) {
	if patientID <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`
		SELECT user_id, patient_id, phone, full_name, created_at, bound_at_ns, verified_at
		FROM user_links WHERE patient_id = ? AND verified_at IS NOT NULL AND verified_at != ''`, patientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UserLink
	for rows.Next() {
		var u UserLink
		var verified sql.NullString
		if err := rows.Scan(&u.UserID, &u.PatientID, &u.Phone, &u.FullName, &u.CreatedAt, &u.BoundAtNS, &verified); err != nil {
			return nil, err
		}
		if verified.Valid {
			u.VerifiedAt = verified.String
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// VerifiedUsersByPhone returns every confirmed MAX binding for the phone (any patient_id).
// Used for bot notices/reminders across EMR cards that share a contact number — not for LK OTP ACL.
func (s *Storage) VerifiedUsersByPhone(phone string) ([]UserLink, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return nil, nil
	}
	rows, err := s.db.Query(`
		SELECT user_id, patient_id, phone, full_name, created_at, bound_at_ns, verified_at
		FROM user_links
		WHERE phone = ? AND patient_id > 0 AND verified_at IS NOT NULL AND verified_at != ''
		ORDER BY verified_at DESC, user_id DESC`, phone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserLink
	for rows.Next() {
		var u UserLink
		var verified sql.NullString
		if err := rows.Scan(&u.UserID, &u.PatientID, &u.Phone, &u.FullName, &u.CreatedAt, &u.BoundAtNS, &verified); err != nil {
			return nil, err
		}
		if verified.Valid {
			u.VerifiedAt = verified.String
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// IsVerifiedOnPhone reports whether the MAX user has a confirmed binding on this phone.
func (s *Storage) IsVerifiedOnPhone(userID int64, phone string) (bool, error) {
	phone = strings.TrimSpace(phone)
	if userID <= 0 || phone == "" {
		return false, nil
	}
	var n int
	err := s.db.QueryRow(`
		SELECT COUNT(1) FROM user_links
		WHERE user_id = ? AND phone = ? AND patient_id > 0
		  AND verified_at IS NOT NULL AND verified_at != ''`, userID, phone).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// CanReceivePatientNotice applies link and phone-family rules.
// Direct verified links qualify here. Live delivery must first prove the card is still
// on the contact phone via SearchByPhone (reminders.CanReceivePatientNotice).
// Phone-verified users qualify for confirmed minors and for adults with no verified
// MAX link (orphan family card). Adults claimed by another independent binding stay mutual-forbid.
func (s *Storage) CanReceivePatientNotice(userID, patientID int64, patientPhone string, patientIsMinor bool) (bool, error) {
	ok, err := s.IsLinked(userID, patientID)
	if err != nil || ok {
		return ok, err
	}
	if !patientIsMinor {
		links, lerr := s.UsersByPatientID(patientID)
		if lerr != nil {
			return false, lerr
		}
		if len(links) > 0 {
			return false, nil
		}
	}
	return s.IsVerifiedOnPhone(userID, patientPhone)
}

// DistinctPatientIDs returns all patient_id values from user_links.
func (s *Storage) DistinctPatientIDs() ([]int64, error) {
	rows, err := s.db.Query(`SELECT DISTINCT patient_id FROM user_links WHERE patient_id > 0 AND verified_at IS NOT NULL AND verified_at != '' ORDER BY patient_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Storage) WasReminderSent(planningID int64, kind string, userID int64) (bool, error) {
	var n int
	// user_id=0 is a legacy "global" mark from before per-recipient tracking.
	err := s.db.QueryRow(`
		SELECT 1 FROM reminder_log
		WHERE planning_id = ? AND kind = ? AND (user_id = ? OR user_id = 0)
		LIMIT 1`,
		planningID, kind, userID).Scan(&n)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Storage) MarkReminderSent(planningID int64, kind string, userID int64) error {
	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO reminder_log (planning_id, kind, user_id) VALUES (?, ?, ?)`,
		planningID, kind, userID)
	return err
}
