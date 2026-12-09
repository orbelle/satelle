package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AnswerKeyFile is the per-machine secret satelled's gRPC answer call
// requires (sent as x-satelle-answer-key). It lives in the satelle home,
// mode 0600, so only this OS user's own UI can read it; the edit gate refuses
// an agent session's line naming it.
const AnswerKeyFile = "answer-key"

func AnswerKeyPath(home string) string { return filepath.Join(home, AnswerKeyFile) }

// AnswerKey returns this machine's answer key, creating it once, as MachineID
// creates the machine id: concurrent first callers agree on one key.
func AnswerKey(home string) (string, error) {
	if k, ok := ReadAnswerKey(home); ok {
		return k, nil
	}
	if strings.TrimSpace(home) == "" {
		return "", errors.New("no satelle home for the answer key")
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	if err := createOnce(home, AnswerKeyFile, hex.EncodeToString(buf)+"\n"); err != nil {
		return "", err
	}
	if k, ok := ReadAnswerKey(home); ok {
		return k, nil
	}
	return "", fmt.Errorf("cannot read %s", AnswerKeyPath(home))
}

func ReadAnswerKey(home string) (string, bool) {
	if strings.TrimSpace(home) == "" {
		return "", false
	}
	b, err := os.ReadFile(AnswerKeyPath(home))
	if err != nil {
		return "", false
	}
	k := strings.TrimSpace(string(b))
	return k, k != ""
}

// createOnce writes body to home/name unless the file exists, through a
// private temp file (0600 on unix) hard-linked into place, so a concurrent
// creator's file wins and nobody sees a partial write.
func createOnce(home, name, body string) error {
	if err := os.MkdirAll(home, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(home, name+".*")
	if err != nil {
		return err
	}
	_, werr := tmp.WriteString(body)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		if err := os.Link(tmp.Name(), filepath.Join(home, name)); err != nil && !errors.Is(err, os.ErrExist) {
			werr = err
		}
	}
	_ = os.Remove(tmp.Name())
	return werr
}
