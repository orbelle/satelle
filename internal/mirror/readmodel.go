package mirror

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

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
