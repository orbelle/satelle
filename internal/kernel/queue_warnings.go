package kernel

import "fmt"

type QueueWarning struct {
	File  string `json:"file"`
	Field string `json:"field"`
	ID    string `json:"id"`
}

func (w QueueWarning) String() string {
	return fmt.Sprintf("%s: %s %s: this repository's ledger does not hold it", w.File, w.Field, w.ID)
}

func (k *Kernel) QueueWarnings() ([]QueueWarning, error) {
	out := []QueueWarning{}
	for _, name := range sortedKeys(k.Queues) {
		q := k.Queues[name]
		file := k.RelPath(q.File)
		check := func(field, id string) error {
			events, err := k.Ledger.Read(id)
			if err != nil {
				return err
			}
			if len(events) == 0 {
				out = append(out, QueueWarning{File: file, Field: field, ID: id})
			}
			return nil
		}
		if q.ID != "" {
			if err := check("id", q.ID); err != nil {
				return out, err
			}
		}
		if q.Trigger != nil && q.Trigger.Task != "" {
			if err := check("trigger task", q.Trigger.Task); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}
