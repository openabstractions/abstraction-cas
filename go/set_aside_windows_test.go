package cas

import (
	"errors"
	"testing"
	"time"

	identity "github.com/openabstractions/abstraction-identity"
)

func TestSetAsideRefusesUNCBeforeCallingPredicate(t *testing.T) {
	path := `\\unused.invalid\fixture\record`
	moved, err := SetAside(path, 16, func([]byte) bool {
		t.Error("off-machine record was read")
		return true
	}, time.Now())
	if moved != "" || !errors.Is(err, identity.ErrNotLocalPath) {
		t.Fatal(moved, err)
	}
}
