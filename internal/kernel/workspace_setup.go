package kernel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bobmcallan/satelle/internal/reporeg"
	"github.com/bobmcallan/satelle/internal/setuplist"
)

func WorkspaceSetupProblems(root string) []error {
	data, err := reporeg.ReadRegular(filepath.Join(root, WorkspaceSetupFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return []error{fmt.Errorf("%s: %w", WorkspaceSetupFile, err)}
	}
	_, err = setuplist.Parse(data)
	if err == nil {
		return nil
	}
	each := []error{err}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		each = j.Unwrap()
	}
	out := make([]error, len(each))
	for i, e := range each {
		out[i] = fmt.Errorf("%s: %w", WorkspaceSetupFile, e)
	}
	return out
}
