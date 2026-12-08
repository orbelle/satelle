package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type MovedTo struct {
	Project   string `json:"project"`
	ProjectID string `json:"project_id,omitempty"`
	Item      string `json:"item"`
}

func (m MovedTo) Text() string {
	if m.ProjectID == "" {
		return fmt.Sprintf("project %s as %s", m.Project, m.Item)
	}
	return fmt.Sprintf("project %s (%s) as %s", m.Project, m.ProjectID, m.Item)
}

func (s *Store) movedPath(item string) string { return filepath.Join(s.dir, "moved", item+".json") }

func (s *Store) MarkMoved(item string, to MovedTo) error {
	if err := s.refuseWrite(); err != nil {
		return err
	}
	if !ValidItem(item) {
		return fmt.Errorf("ledger: invalid item id %q", item)
	}
	body, err := json.Marshal(to)
	if err != nil {
		return err
	}
	path := s.movedPath(item)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("ledger: mark %s moved: %w", item, err)
	}
	if err := writeAtomic(path, body); err != nil {
		return fmt.Errorf("ledger: mark %s moved: %w", item, err)
	}
	return nil
}

func (s *Store) MovedRecord(item string) (MovedTo, bool, error) {
	if !ValidItem(item) {
		return MovedTo{}, false, fmt.Errorf("ledger: invalid item id %q", item)
	}
	body, err := os.ReadFile(s.movedPath(item))
	if errors.Is(err, os.ErrNotExist) {
		return MovedTo{}, false, nil
	}
	if err != nil {
		return MovedTo{}, false, fmt.Errorf("ledger: read moved record of %s: %w", item, err)
	}
	var to MovedTo
	if err := json.Unmarshal(body, &to); err != nil {
		return MovedTo{}, false, fmt.Errorf("ledger: moved record of %s: %w", item, err)
	}
	return to, true, nil
}
