package cursor

import (
	"errors"
	"testing"

	"github.com/bobmcallan/satelle/internal/integration/common"
)

func TestAssessAutoModeUnavailable(t *testing.T) {
	a, err := Hook{}.AssessAutoMode(common.AssessInput{Commands: []common.Sourced{{Value: "go", Source: "x.sh:1"}}})
	if !errors.Is(err, common.ErrAssessUnavailable) || a.Body != nil || err.Error() != Name+" is unavailable for assess" {
		t.Errorf("AssessAutoMode = (%+v, %v), want %s is unavailable for assess", a, err, Name)
	}
}
