package mirror

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	sqlite "modernc.org/sqlite"
)

const DefaultDirName = "serve"

const DefaultDBName = "mirror.db"

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func DefaultPath(globalDir string) string {
	return filepath.Join(globalDir, DefaultDirName, DefaultDBName)
}

func ServerLogPath(globalDir string) string {
	return filepath.Join(globalDir, DefaultDirName, "server.log")
}

func DoctorLogPath(globalDir string) string {
	return filepath.Join(globalDir, DefaultDirName, "doctor.log")
}

func (s *Store) migrate() error {
	var hadKindDigests int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'kind_digests'`).Scan(&hadKindDigests); err != nil {
		return err
	}
	if err := s.createTables(); err != nil {
		return err
	}
	for _, stmt := range []string{
		`ALTER TABLE partitions ADD COLUMN snap_hash TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE partitions ADD COLUMN seeded INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE partitions ADD COLUMN source TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE partitions ADD COLUMN pushed_loopback INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			if !strings.Contains(err.Error(), "duplicate column name") {
				return err
			}
		}
	}
	if hadKindDigests == 0 {
		if _, err := s.db.Exec(`UPDATE partitions SET snap_hash = ''`); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) createTables() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS partitions (
  repo_key   TEXT PRIMARY KEY,
  slug       TEXT NOT NULL DEFAULT '',
  seq        INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS items (
  repo_key TEXT NOT NULL,
  kind     TEXT NOT NULL,
  id       TEXT NOT NULL,
  payload  TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (repo_key, kind, id)
);
CREATE INDEX IF NOT EXISTS idx_items_repo_kind ON items(repo_key, kind);
CREATE TABLE IF NOT EXISTS docs (
  repo_key TEXT NOT NULL,
  kind     TEXT NOT NULL,
  name     TEXT NOT NULL,
  payload  TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (repo_key, kind, name)
);
CREATE TABLE IF NOT EXISTS kind_digests (
  repo_key TEXT NOT NULL,
  kind     TEXT NOT NULL,
  sum      TEXT NOT NULL,
  PRIMARY KEY (repo_key, kind)
);
`)
	return err
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) TouchPartition(ctx context.Context, repoKey, slug string, now time.Time) (seq int64, err error) {
	return s.TouchPush(ctx, repoKey, slug, now, false)
}

func (s *Store) TouchPush(ctx context.Context, repoKey, slug string, now time.Time, loopback bool) (seq int64, err error) {
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		return 0, fmt.Errorf("mirror: empty repo_key")
	}
	if IsReadModelKey(repoKey) {
		return 0, ErrReadModelPartition
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO partitions (repo_key, slug, seq, updated_at, pushed_loopback) VALUES (?, ?, 1, '', 0)
ON CONFLICT(repo_key) DO UPDATE SET
  seq = seq + 1,
  slug = CASE WHEN excluded.slug != '' THEN excluded.slug ELSE partitions.slug END,
  pushed_loopback = CASE WHEN ? THEN partitions.pushed_loopback ELSE 0 END
WHERE partitions.source = ''
`, repoKey, slug, loopback)
	if err != nil {
		return 0, err
	}
	var source string
	if err = s.db.QueryRowContext(ctx, `SELECT seq, source FROM partitions WHERE repo_key = ?`, repoKey).Scan(&seq, &source); err != nil {
		return 0, err
	}
	if source != "" {
		return 0, ErrReadModelPartition
	}
	return seq, nil
}

func (s *Store) MarkFresh(ctx context.Context, repoKey string, now time.Time) error {
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		return fmt.Errorf("mirror: empty repo_key")
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE partitions SET updated_at = ? WHERE repo_key = ?`,
		now.UTC().Format(time.RFC3339Nano), repoKey)
	return err
}

func (s *Store) SnapshotHash(ctx context.Context, repoKey string) (string, error) {
	var h string
	err := s.db.QueryRowContext(ctx, `SELECT snap_hash FROM partitions WHERE repo_key = ?`, repoKey).Scan(&h)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return h, err
}

func (s *Store) PartitionSeeded(ctx context.Context, repoKey string) (bool, error) {
	var seeded int
	err := s.db.QueryRowContext(ctx, `SELECT seeded FROM partitions WHERE repo_key = ?`, repoKey).Scan(&seeded)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return seeded == 1, err
}

func (s *Store) MarkSeeded(ctx context.Context, repoKey string) error {
	if IsReadModelKey(repoKey) {
		return ErrReadModelPartition
	}
	_, err := s.db.ExecContext(ctx, `UPDATE partitions SET seeded = 1 WHERE repo_key = ?`, repoKey)
	return err
}

func (s *Store) GetPartition(ctx context.Context, repoKey string) (p Partition, ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `
SELECT repo_key, slug, seq, updated_at FROM partitions WHERE repo_key = ?
`, repoKey).Scan(&p.RepoKey, &p.Slug, &p.Seq, &p.UpdatedAt)
	if err == sql.ErrNoRows {
		return Partition{}, false, nil
	}
	if err != nil {
		return Partition{}, false, err
	}
	return p, true, nil
}

const upsertItemSQL = `
INSERT INTO items (repo_key, kind, id, payload, updated_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(repo_key, kind, id) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at
`

func (s *Store) UpsertItem(ctx context.Context, repoKey, kind, id string, payload any, now time.Time) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	at := now.UTC().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(ctx, upsertItemSQL, repoKey, kind, id, string(b), at)
	return err
}

type KindRows struct {
	Kind  string
	Items []ItemRow
}

type CollisionError struct {
	Kind string
	ID   string
}

func (e *CollisionError) Error() string {
	return fmt.Sprintf("mirror: snapshot has duplicate item kind=%s id=%q", e.Kind, e.ID)
}

func duplicateItemID(items []ItemRow) (string, bool) {
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		if _, ok := seen[it.ID]; ok {
			return it.ID, true
		}
		seen[it.ID] = struct{}{}
	}
	return "", false
}

func isUniqueConstraint(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code()&0xff == 19
	}
	return strings.Contains(err.Error(), "UNIQUE constraint")
}

func (s *Store) ApplySnapshot(ctx context.Context, repoKey string, replace, merge []KindRows, now time.Time, loopback bool) error {
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		return fmt.Errorf("mirror: empty repo_key")
	}
	if IsReadModelKey(repoKey) {
		return ErrReadModelPartition
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var prev, source string
	if err := tx.QueryRowContext(ctx, `SELECT snap_hash, source FROM partitions WHERE repo_key = ?`, repoKey).Scan(&prev, &source); err != nil && err != sql.ErrNoRows {
		return err
	}
	if source != "" {
		return ErrReadModelPartition
	}
	valid := prev != ""
	at := now.UTC().Format(time.RFC3339Nano)
	for _, kr := range replace {
		if id, dup := duplicateItemID(kr.Items); dup {
			return &CollisionError{Kind: kr.Kind, ID: id}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE repo_key = ? AND kind = ?`, repoKey, kr.Kind); err != nil {
			return err
		}
		for _, it := range kr.Items {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO items (repo_key, kind, id, payload, updated_at) VALUES (?, ?, ?, ?, ?)
`, repoKey, kr.Kind, it.ID, it.Payload, at); err != nil {
				if isUniqueConstraint(err) {
					return &CollisionError{Kind: kr.Kind, ID: it.ID}
				}
				return err
			}
		}
		var sum digestSum
		sum.addRows(kr.Kind, kr.Items)
		if err := storeKindSum(ctx, tx, repoKey, kr.Kind, sum); err != nil {
			return err
		}
		if kr.Kind == "story" {
			if _, err := tx.ExecContext(ctx, `UPDATE partitions SET seeded = 1 WHERE repo_key = ?`, repoKey); err != nil {
				return err
			}
		}
	}
	for _, kr := range merge {
		sum, known, err := loadKindSum(ctx, tx, repoKey, kr.Kind)
		if err != nil {
			return err
		}
		track := known || valid
		for _, it := range kr.Items {
			if track {
				var old string
				err := tx.QueryRowContext(ctx, `SELECT payload FROM items WHERE repo_key = ? AND kind = ? AND id = ?`, repoKey, kr.Kind, it.ID).Scan(&old)
				switch {
				case err == nil:
					sum.sub(rowHash(kr.Kind, it.ID, old))
				case err != sql.ErrNoRows:
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, upsertItemSQL, repoKey, kr.Kind, it.ID, it.Payload, at); err != nil {
				return err
			}
			if track {
				sum.add(rowHash(kr.Kind, it.ID, it.Payload))
			}
		}
		if track {
			if err := storeKindSum(ctx, tx, repoKey, kr.Kind, sum); err != nil {
				return err
			}
		}
	}
	hash, err := partitionDigest(ctx, tx, repoKey, valid)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE partitions SET snap_hash = ? WHERE repo_key = ?`, hash, repoKey); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE partitions SET pushed_loopback = `+pushedLoopbackAfter(replace, loopback)+` WHERE repo_key = ?`, repoKey); err != nil {
		return err
	}
	return tx.Commit()
}

func pushedLoopbackAfter(replace []KindRows, loopback bool) string {
	if !loopback {
		return "0"
	}
	board, identity := false, false
	for _, kr := range replace {
		board = board || kr.Kind == KindBoard
		identity = identity || kr.Kind == "identity"
	}
	if board && identity {
		return "1"
	}
	return "pushed_loopback"
}

func (s *Store) ReplaceKind(ctx context.Context, repoKey, kind string, items []ItemRow, now time.Time) error {
	return s.ApplySnapshot(ctx, repoKey, []KindRows{{Kind: kind, Items: items}}, nil, now, false)
}

func (s *Store) UpsertItems(ctx context.Context, repoKey, kind string, items []ItemRow, now time.Time) error {
	return s.ApplySnapshot(ctx, repoKey, nil, []KindRows{{Kind: kind, Items: items}}, now, false)
}

type ItemRow struct {
	ID      string
	Payload string
}

func (s *Store) ListItems(ctx context.Context, repoKey, kind string) ([]ItemRow, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, payload FROM items WHERE repo_key = ? AND kind = ? ORDER BY id
`, repoKey, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ItemRow
	for rows.Next() {
		var r ItemRow
		if err := rows.Scan(&r.ID, &r.Payload); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetItem(ctx context.Context, repoKey, kind, id string) (string, error) {
	var payload string
	err := s.db.QueryRowContext(ctx, `
SELECT payload FROM items WHERE repo_key = ? AND kind = ? AND id = ?
`, repoKey, kind, id).Scan(&payload)
	return payload, err
}

func (s *Store) ListPartitions(ctx context.Context) ([]Partition, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT repo_key, slug, seq, updated_at FROM partitions WHERE source = '' ORDER BY slug, repo_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Partition
	for rows.Next() {
		var p Partition
		if err := rows.Scan(&p.RepoKey, &p.Slug, &p.Seq, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) FindBySlug(ctx context.Context, slug string) (p Partition, ok bool, err error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return Partition{}, false, nil
	}
	err = s.db.QueryRowContext(ctx, `
SELECT repo_key, slug, seq, updated_at FROM partitions WHERE slug = ? AND source = '' ORDER BY repo_key LIMIT 1
`, slug).Scan(&p.RepoKey, &p.Slug, &p.Seq, &p.UpdatedAt)
	if err == sql.ErrNoRows {
		return Partition{}, false, nil
	}
	if err != nil {
		return Partition{}, false, err
	}
	return p, true, nil
}

type Partition struct {
	RepoKey   string
	Slug      string
	Seq       int64
	UpdatedAt string
}

type PartitionDetail struct {
	Partition
	Stories int
	Tasks   int
	Docs    int
	Path    string
}

func (s *Store) DeletePartition(ctx context.Context, repoKey string) error {
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		return fmt.Errorf("mirror: empty repo_key")
	}
	if IsReadModelKey(repoKey) {
		return ErrReadModelPartition
	}
	return s.deletePartition(ctx, repoKey)
}

func (s *Store) deletePartition(ctx context.Context, repoKey string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE repo_key = ?`, repoKey); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM docs WHERE repo_key = ?`, repoKey); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM kind_digests WHERE repo_key = ?`, repoKey); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM partitions WHERE repo_key = ?`, repoKey); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CountItems(ctx context.Context, repoKey, kind string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM items WHERE repo_key = ? AND kind = ?
`, repoKey, kind).Scan(&n)
	return n, err
}

func (s *Store) ListPartitionDetails(ctx context.Context) ([]PartitionDetail, error) {
	parts, err := s.ListPartitions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PartitionDetail, 0, len(parts))
	for _, p := range parts {
		d := PartitionDetail{Partition: p}
		if d.Stories, err = s.CountItems(ctx, p.RepoKey, "story"); err != nil {
			return nil, err
		}
		if d.Tasks, err = s.CountItems(ctx, p.RepoKey, "task"); err != nil {
			return nil, err
		}
		if d.Docs, err = s.CountItems(ctx, p.RepoKey, "doc"); err != nil {
			return nil, err
		}
		if payload, err := s.GetItem(ctx, p.RepoKey, "identity", "meta"); err == nil {
			var meta IdentityMeta
			if json.Unmarshal([]byte(payload), &meta) == nil {
				d.Path = strings.TrimSpace(meta.RepoRoot)
			}
		}
		out = append(out, d)
	}
	return out, nil
}

func (s *Store) SignedIn(ctx context.Context) *User {
	var payload string
	err := s.db.QueryRowContext(ctx, `
SELECT payload FROM items WHERE kind = 'identity' AND id = 'meta'
ORDER BY updated_at DESC LIMIT 1`).Scan(&payload)
	if err != nil {
		return nil
	}
	var meta IdentityMeta
	if json.Unmarshal([]byte(payload), &meta) != nil || meta.User == nil || meta.User.Name+meta.User.Email == "" {
		return nil
	}
	return meta.User
}

func (s *Store) ApplyChange(ctx context.Context, repoKey, topic string, now time.Time, loopback bool) (seq int64, err error) {
	return s.TouchPush(ctx, repoKey, "", now, loopback)
}

const ReadModelKeyPrefix = "dev:"

var ErrReadModelPartition = errors.New("mirror: partition is satelled's satelle.dev read model; ingest cannot write it")

var errNotReadModelKey = errors.New("mirror: not a read-model key")

func ReadModelKey(server, projectID string) string {
	return ReadModelKeyPrefix + server + "/" + projectID
}

func IsReadModelKey(k string) bool {
	return strings.HasPrefix(strings.TrimSpace(k), ReadModelKeyPrefix)
}

const (
	KindLedgerEvent = "ledger_event"
	KindRequest     = "request"
	KindProject     = "project"
	ProjectRowID    = "meta"
)

type ProjectMeta struct {
	ID     string `json:"id"`
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	Server string `json:"server"`
}

func EventRowID(itemID string, seq int) string { return fmt.Sprintf("%s/%012d", itemID, seq) }

var itemKinds = []string{"story", "task", "execution", "queue"}

func requireReadModelKey(repoKey string) (string, error) {
	repoKey = strings.TrimSpace(repoKey)
	if !IsReadModelKey(repoKey) {
		return "", errNotReadModelKey
	}
	return repoKey, nil
}

func (s *Store) TouchDevPartition(ctx context.Context, repoKey string, meta ProjectMeta) error {
	repoKey, err := requireReadModelKey(repoKey)
	if err != nil {
		return err
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO partitions (repo_key, slug, seq, updated_at, source) VALUES (?, '', 0, '', 'dev')
ON CONFLICT(repo_key) DO NOTHING`, repoKey); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, upsertItemSQL, repoKey, KindProject, ProjectRowID, string(b), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ApplyChain(ctx context.Context, repoKey, itemID, rowKind string, row ItemRow, events, requests []ItemRow, now time.Time) error {
	repoKey, err := requireReadModelKey(repoKey)
	if err != nil {
		return err
	}
	if !slices.Contains(itemKinds, rowKind) {
		return fmt.Errorf("mirror: %q is not an item kind", rowKind)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	at := now.UTC().Format(time.RFC3339Nano)
	lo, hi := prefixRange(itemID + "/")
	for _, kr := range []KindRows{{Kind: KindLedgerEvent, Items: events}, {Kind: KindRequest, Items: requests}} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE repo_key = ? AND kind = ? AND id >= ? AND id < ?`, repoKey, kr.Kind, lo, hi); err != nil {
			return err
		}
		for _, it := range kr.Items {
			if _, err := tx.ExecContext(ctx, `INSERT INTO items (repo_key, kind, id, payload, updated_at) VALUES (?, ?, ?, ?, ?)`,
				repoKey, kr.Kind, it.ID, it.Payload, at); err != nil {
				return err
			}
		}
	}
	for _, k := range itemKinds {
		if k == rowKind {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE repo_key = ? AND kind = ? AND id = ?`, repoKey, k, itemID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, upsertItemSQL, repoKey, rowKind, itemID, row.Payload, at); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteDevPartition(ctx context.Context, repoKey string) error {
	repoKey, err := requireReadModelKey(repoKey)
	if err != nil {
		return err
	}
	return s.deletePartition(ctx, repoKey)
}

func (s *Store) ListDevPartitions(ctx context.Context) ([]DevPartition, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT p.repo_key, p.slug, p.seq, p.updated_at, COALESCE(i.payload, '')
FROM partitions p LEFT JOIN items i ON i.repo_key = p.repo_key AND i.kind = ? AND i.id = ?
WHERE p.source = 'dev' ORDER BY p.repo_key`, KindProject, ProjectRowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DevPartition
	for rows.Next() {
		var d DevPartition
		var payload string
		if err := rows.Scan(&d.RepoKey, &d.Slug, &d.Seq, &d.UpdatedAt, &payload); err != nil {
			return nil, err
		}
		if payload != "" {
			_ = json.Unmarshal([]byte(payload), &d.Project)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type DevPartition struct {
	Partition
	Project ProjectMeta
}

func (s *Store) ListItemsPrefix(ctx context.Context, repoKey, kind, prefix string) ([]ItemRow, error) {
	lo, hi := prefixRange(prefix)
	rows, err := s.db.QueryContext(ctx, `
SELECT id, payload FROM items WHERE repo_key = ? AND kind = ? AND id >= ? AND id < ? ORDER BY id`, repoKey, kind, lo, hi)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ItemRow
	for rows.Next() {
		var r ItemRow
		if err := rows.Scan(&r.ID, &r.Payload); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func prefixRange(prefix string) (lo, hi string) { return prefix, prefix + "\U0010FFFF" }

func (s *Store) LoopbackBoard(ctx context.Context, server string, projectKeys []string) (board Board, asOf time.Time, ok bool, err error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Board{}, time.Time{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `
SELECT p.repo_key, p.updated_at, i.payload FROM partitions p
JOIN items i ON i.repo_key = p.repo_key AND i.kind = 'identity' AND i.id = 'meta'
WHERE p.source = '' AND p.pushed_loopback = 1`)
	if err != nil {
		return Board{}, time.Time{}, false, err
	}
	best, bestAt := "", time.Time{}
	for rows.Next() {
		var key, updated, payload string
		if err := rows.Scan(&key, &updated, &payload); err != nil {
			rows.Close()
			return Board{}, time.Time{}, false, err
		}
		var meta IdentityMeta
		if json.Unmarshal([]byte(payload), &meta) != nil || meta.Hosted == nil {
			continue
		}
		if !SameServer(meta.Hosted.Server, server) || !slices.Contains(projectKeys, strings.TrimSpace(meta.Hosted.Project)) {
			continue
		}
		at, _ := Partition{UpdatedAt: updated}.LastIngest()
		if best == "" || at.After(bestAt) {
			best, bestAt = key, at
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Board{}, time.Time{}, false, err
	}
	if best == "" {
		return Board{}, time.Time{}, false, nil
	}
	var payload string
	err = tx.QueryRowContext(ctx, `SELECT payload FROM items WHERE repo_key = ? AND kind = ? AND id = ?`, best, KindBoard, BoardRowID).Scan(&payload)
	if err == sql.ErrNoRows {
		return Board{}, time.Time{}, false, nil
	}
	if err != nil {
		return Board{}, time.Time{}, false, err
	}
	if err := json.Unmarshal([]byte(payload), &board); err != nil {
		return Board{}, time.Time{}, false, nil
	}
	return board, bestAt, true, nil
}

func SameServer(a, b string) bool {
	norm := func(s string) string { return strings.TrimRight(strings.ToLower(strings.TrimSpace(s)), "/") }
	return norm(a) != "" && norm(a) == norm(b)
}
