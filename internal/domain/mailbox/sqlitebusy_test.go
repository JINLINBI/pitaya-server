package mailbox

import (
	"errors"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/domain/inventory"
)

func TestSQLiteBusyDetectsLockErrors(t *testing.T) {
	if !sqliteBusy(errors.New("database table is locked: database is deadlocked (6)")) {
		t.Fatal("want deadlock detected")
	}
	if !sqliteBusy(errors.New("database is locked (5)")) {
		t.Fatal("want busy detected")
	}
	if sqliteBusy(nil) || sqliteBusy(ErrAlreadyClaimed) || sqliteBusy(inventory.ErrNotEnough) {
		t.Fatal("business errors must not look like sqlite busy")
	}
}
