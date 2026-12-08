package mirror

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
)

type digestSum [32]byte

const stateDigestPrefix = "satelle-state-v1\x00"

func rowHash(kind, id, payload string) digestSum {
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(id))
	h.Write([]byte{0})
	h.Write([]byte(payload))
	var out digestSum
	copy(out[:], h.Sum(nil))
	return out
}

func (s *digestSum) add(o digestSum) {
	carry := 0
	for i := len(s) - 1; i >= 0; i-- {
		v := int(s[i]) + int(o[i]) + carry
		s[i] = byte(v)
		carry = v >> 8
	}
}

func (s *digestSum) sub(o digestSum) {
	borrow := 0
	for i := len(s) - 1; i >= 0; i-- {
		v := int(s[i]) - int(o[i]) - borrow
		borrow = 0
		if v < 0 {
			v += 256
			borrow = 1
		}
		s[i] = byte(v)
	}
}

func (s *digestSum) addRows(kind string, rows []ItemRow) {
	for _, r := range rows {
		s.add(rowHash(kind, r.ID, r.Payload))
	}
}

func (s digestSum) String() string { return hex.EncodeToString(s[:]) }

func parseDigestSum(v string) (digestSum, error) {
	var out digestSum
	b, err := hex.DecodeString(v)
	if err != nil || len(b) != len(out) {
		return out, fmt.Errorf("mirror: bad kind digest %q", v)
	}
	copy(out[:], b)
	return out, nil
}

func (s digestSum) finalise() string {
	h := sha256.New()
	h.Write([]byte(stateDigestPrefix))
	h.Write(s[:])
	return hex.EncodeToString(h.Sum(nil))
}

func StateDigest(snap Snapshot) string {
	replace, merge := snapshotKindRows(snap)
	var sum digestSum
	for _, groups := range [][]KindRows{replace, merge} {
		for _, kr := range groups {
			sum.addRows(kr.Kind, kr.Items)
		}
	}
	return sum.finalise()
}

func loadKindSum(ctx context.Context, tx *sql.Tx, repoKey, kind string) (digestSum, bool, error) {
	var v string
	err := tx.QueryRowContext(ctx, `SELECT sum FROM kind_digests WHERE repo_key = ? AND kind = ?`, repoKey, kind).Scan(&v)
	if err == sql.ErrNoRows {
		return digestSum{}, false, nil
	}
	if err != nil {
		return digestSum{}, false, err
	}
	sum, err := parseDigestSum(v)
	return sum, err == nil, err
}

func storeKindSum(ctx context.Context, tx *sql.Tx, repoKey, kind string, sum digestSum) error {
	_, err := tx.ExecContext(ctx, `
INSERT INTO kind_digests (repo_key, kind, sum) VALUES (?, ?, ?)
ON CONFLICT(repo_key, kind) DO UPDATE SET sum = excluded.sum
`, repoKey, kind, sum.String())
	return err
}

func partitionDigest(ctx context.Context, tx *sql.Tx, repoKey string, valid bool) (string, error) {
	if !valid {
		var uncovered int
		err := tx.QueryRowContext(ctx, `
SELECT 1 FROM (SELECT DISTINCT kind FROM items WHERE repo_key = ?) i
WHERE NOT EXISTS (SELECT 1 FROM kind_digests k WHERE k.repo_key = ? AND k.kind = i.kind) LIMIT 1
`, repoKey, repoKey).Scan(&uncovered)
		if err == nil {
			return "", nil
		}
		if err != sql.ErrNoRows {
			return "", err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT sum FROM kind_digests WHERE repo_key = ?`, repoKey)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var total digestSum
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return "", err
		}
		s, err := parseDigestSum(v)
		if err != nil {
			return "", err
		}
		total.add(s)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return total.finalise(), nil
}
