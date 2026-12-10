package mirror

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bobmcallan/satelle/internal/item"
	"github.com/bobmcallan/satelle/internal/ledger"
)

var ErrPartitionUnknown = errors.New(CodePartitionUnknown)

var ErrNoEvents = errors.New("mirror: no events to append")

var ErrChainLinks = errors.New("mirror: the events do not link to the stored chain or their hashes do not match their content")

func PartitionUnknown(repoKey string) error {
	return fmt.Errorf("%w: partition %s has no full snapshot; post one", ErrPartitionUnknown, repoKey)
}

type Stale struct {
	Head    string
	Missing []ledger.Event
}

type Appended struct {
	Head  string
	First int
	Stale *Stale
}

type Head struct {
	Item string
	Hash string
	Seq  int
}

type Blob struct {
	Token     int64
	Item      string
	Name      string
	SHA256    string
	Size      int64
	MediaType string
	Body      []byte
	StoredAt  time.Time
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func localKey(repoKey string) (string, error) {
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		return "", fmt.Errorf("mirror: empty repo_key")
	}
	if IsReadModelKey(repoKey) {
		return "", ErrReadModelPartition
	}
	return repoKey, nil
}

func seededIn(ctx context.Context, q queryer, repoKey string) error {
	var seeded int
	var source string
	err := q.QueryRowContext(ctx, `SELECT seeded, source FROM partitions WHERE repo_key = ?`, repoKey).Scan(&seeded, &source)
	switch {
	case err == sql.ErrNoRows:
		return PartitionUnknown(repoKey)
	case err != nil:
		return err
	case source != "":
		return ErrReadModelPartition
	case seeded != 1:
		return PartitionUnknown(repoKey)
	}
	return nil
}

func storedEvents(ctx context.Context, q queryer, repoKey, itemID string) ([]ledger.Event, error) {
	query := `SELECT payload FROM items WHERE repo_key = ? AND kind = ?`
	args := []any{repoKey, KindLedgerEvent}
	if itemID != "" {
		query += ` AND json_extract(payload, '$.item') = ?`
		args = append(args, itemID)
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ledger.Event
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var e Event
		if json.Unmarshal([]byte(payload), &e) != nil {
			continue
		}
		e.Normalize()
		out = append(out, e.Ledger())
	}
	return out, rows.Err()
}

func walkChains(events []ledger.Event) map[string][]ledger.Event {
	next := map[string]map[string]ledger.Event{}
	for _, e := range events {
		byPrev := next[e.Item]
		if byPrev == nil {
			byPrev = map[string]ledger.Event{}
			next[e.Item] = byPrev
		}
		if _, ok := byPrev[e.Prev]; !ok {
			byPrev[e.Prev] = e
		}
	}
	out := make(map[string][]ledger.Event, len(next))
	for id, byPrev := range next {
		var chain []ledger.Event
		seen := map[string]bool{}
		for prev := ""; !seen[prev]; {
			e, ok := byPrev[prev]
			if !ok {
				break
			}
			seen[prev] = true
			chain = append(chain, e)
			prev = e.Hash
		}
		if len(chain) > 0 {
			out[id] = chain
		}
	}
	return out
}

func chainOf(ctx context.Context, q queryer, repoKey, itemID string) ([]ledger.Event, error) {
	events, err := storedEvents(ctx, q, repoKey, itemID)
	if err != nil {
		return nil, err
	}
	return walkChains(events)[itemID], nil
}

func (s *Store) LocalChain(ctx context.Context, repoKey, itemID string) ([]ledger.Event, error) {
	repoKey, err := localKey(repoKey)
	if err != nil {
		return nil, err
	}
	return chainOf(ctx, s.db, repoKey, itemID)
}

func (s *Store) ChainHeads(ctx context.Context, repoKey string) ([]Head, error) {
	repoKey, err := localKey(repoKey)
	if err != nil {
		return nil, err
	}
	events, err := storedEvents(ctx, s.db, repoKey, "")
	if err != nil {
		return nil, err
	}
	chains := walkChains(events)
	out := make([]Head, 0, len(chains))
	for id, chain := range chains {
		out = append(out, Head{Item: id, Hash: chain[len(chain)-1].Hash, Seq: len(chain)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Item < out[j].Item })
	return out, nil
}

func ChainAfter(chain []ledger.Event, hash string) ([]ledger.Event, bool) {
	if hash == "" {
		return chain, true
	}
	for i, e := range chain {
		if e.Hash == hash {
			return chain[i+1:], true
		}
	}
	return nil, false
}

func (s *Store) AppendChain(ctx context.Context, repoKey, itemID, prev string, events []ledger.Event, now time.Time) (Appended, error) {
	repoKey, err := localKey(repoKey)
	if err != nil {
		return Appended{}, err
	}
	if len(events) == 0 {
		return Appended{}, ErrNoEvents
	}
	var out Appended
	err = s.write(ctx, func(tx *writeTx) error {
		if err := seededIn(ctx, tx, repoKey); err != nil {
			return err
		}
		stored, err := chainOf(ctx, tx, repoKey, itemID)
		if err != nil {
			return err
		}
		head := ""
		if len(stored) > 0 {
			head = stored[len(stored)-1].Hash
		}
		if prev != head {
			missing, ok := ChainAfter(stored, prev)
			if !ok {
				missing = stored
			}
			out = Appended{Head: head, First: len(stored) + 1, Stale: &Stale{Head: head, Missing: missing}}
			return nil
		}
		if !ledger.Links(itemID, stored, events) {
			return ErrChainLinks
		}
		merge := []KindRows{{Kind: KindLedgerEvent, Items: eventRows(events)}}
		docs, err := storyDocRows(ctx, tx, repoKey, append(stored, events...), events)
		if err != nil {
			return err
		}
		if len(docs) > 0 {
			merge = append(merge, KindRows{Kind: "story_doc", Items: docs})
		}
		var stats applyStats
		if err := applyInTx(ctx, tx, repoKey, prepareRows(nil, merge), now, true, &stats); err != nil {
			return err
		}
		out = Appended{Head: events[len(events)-1].Hash, First: len(stored) + 1}
		return nil
	})
	return out, err
}

func eventRows(events []ledger.Event) []ItemRow {
	out := make([]ItemRow, 0, len(events))
	for _, e := range events {
		b, err := json.Marshal(EventOf(e))
		if err != nil {
			continue
		}
		out = append(out, ItemRow{ID: e.ID, Payload: string(b)})
	}
	return out
}

func storyDocRows(ctx context.Context, q queryer, repoKey string, chain, added []ledger.Event) ([]ItemRow, error) {
	names := map[string]bool{}
	for _, a := range item.FoldAttachments(added) {
		names[a.Name] = true
	}
	if len(names) == 0 {
		return nil, nil
	}
	latest, versions := item.LatestAttachments(item.FoldAttachments(chain))
	var out []ItemRow
	for _, a := range latest {
		if !names[a.Name] {
			continue
		}
		row := AttachmentRow(a, versions[a.Name], func(sha string) ([]byte, error) {
			var body []byte
			err := q.QueryRowContext(ctx, `SELECT body FROM attachments WHERE repo_key = ? AND sha256 = ? LIMIT 1`, repoKey, sha).Scan(&body)
			return body, err
		})
		b, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}
		out = append(out, ItemRow{ID: row.ID, Payload: string(b)})
	}
	return out, nil
}

func (s *Store) PutAttachment(ctx context.Context, repoKey string, b Blob, now time.Time) (bool, error) {
	repoKey, err := localKey(repoKey)
	if err != nil {
		return false, err
	}
	created := false
	err = s.write(ctx, func(tx *writeTx) error {
		if err := seededIn(ctx, tx, repoKey); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `
INSERT INTO attachments (repo_key, item, name, sha256, size, media_type, body, stored_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(repo_key, item, name, sha256) DO NOTHING`,
			repoKey, b.Item, b.Name, b.SHA256, int64(len(b.Body)), b.MediaType, b.Body, now.UTC().Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		created = n == 1
		return err
	})
	return created, err
}

const blobColumns = `rowid, item, name, sha256, size, media_type, stored_at`

func scanBlob(scan func(dest ...any) error, body *[]byte) (Blob, error) {
	var b Blob
	var at string
	dest := []any{&b.Token, &b.Item, &b.Name, &b.SHA256, &b.Size, &b.MediaType, &at}
	if body != nil {
		dest = append(dest, body)
	}
	if err := scan(dest...); err != nil {
		return Blob{}, err
	}
	b.StoredAt, _ = time.Parse(time.RFC3339Nano, at)
	return b, nil
}

func (s *Store) GetAttachment(ctx context.Context, repoKey, itemID, name, sha string) (Blob, bool, error) {
	repoKey, err := localKey(repoKey)
	if err != nil {
		return Blob{}, false, err
	}
	var body []byte
	b, err := scanBlob(s.db.QueryRowContext(ctx, `SELECT `+blobColumns+`, body FROM attachments
WHERE repo_key = ? AND item = ? AND name = ? AND (? = '' OR sha256 = ?) ORDER BY rowid DESC LIMIT 1`,
		repoKey, itemID, name, sha, sha).Scan, &body)
	if err == sql.ErrNoRows {
		return Blob{}, false, nil
	}
	if err != nil {
		return Blob{}, false, err
	}
	b.Body = body
	return b, true, nil
}

func (s *Store) ListAttachments(ctx context.Context, repoKey string, since int64, limit int) ([]Blob, error) {
	repoKey, err := localKey(repoKey)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+blobColumns+` FROM attachments WHERE repo_key = ? AND rowid > ? ORDER BY rowid LIMIT ?`, repoKey, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Blob
	for rows.Next() {
		b, err := scanBlob(rows.Scan, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
