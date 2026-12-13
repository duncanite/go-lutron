//go:build !windows

package credentials_test

import (
	"path/filepath"
	"testing"

	"github.com/forkcloser/xos"

	"github.com/duncanite/go-lutron/internal/credentials"
)

// TestReserveMakesWhatIsItsOwnersAlone: the directory made for the
// credentials, and each one made on the way to it, is its owner's alone.
// A mode is what says so here, which Windows does not have.
func TestReserveMakesWhatIsItsOwnersAlone(t *testing.T) {
	t.Parallel()

	onTheWay := filepath.Join(t.TempDir(), "made")
	dir := filepath.Join(onTheWay, "for the credentials")

	reserved, err := credentials.Reserve(dir)
	if err != nil {
		t.Fatal(err)
	}

	defer reserved.Discard()

	for _, path := range []string{onTheWay, dir} {
		info, err := xos.Stat(path)
		if err != nil {
			t.Fatal(err)
		}

		if mode := info.Mode().Perm(); mode != 0o700 {
			t.Errorf("%s is %v, want its owner's alone", path, mode)
		}
	}
}
