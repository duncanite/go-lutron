// Package credentials keeps what pairing with a bridge gave as three
// files in a directory: the client's key, its certificate, and the root
// the bridge's certificate chains to. The key is private, its owner's
// alone, by the mode its file is made with: filesystem makes a file of
// such a mode the current user's alone on Windows too, where a mode does
// not say who may read a file.
//
// Writing them is in two steps, around the pairing itself. Reserve,
// before the bridge's button is asked for, makes the directory and the
// file the key will be written into, empty and already private; Save,
// after, writes the key into it and has it take the key's name. So the
// key is never in a file another could open, and a directory that takes
// no file is found out before the bridge signs.
package credentials

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.farcloser.world/filesystem"
	"go.farcloser.world/xos"

	"github.com/duncanite/go-lutron/leap"
)

// The files' names in the directory.
const (
	KeyFile         = "key.pem"
	CertificateFile = "certificate.pem"
	RootFile        = "root.pem"

	// The modes, before the umask: a key that is its owner's alone, in a
	// directory that is too, beside files whoever enters may read.
	keyPermissions    = 0o600
	dirPermissions    = 0o700
	publicPermissions = 0o644
)

// ErrExists is the error of a directory that already holds credentials,
// to test with errors.Is.
var ErrExists = errors.New("credentials are already there")

// Load reads the three files from dir.
func Load(dir string) (*leap.Credentials, error) {
	var (
		credentials leap.Credentials
		err         error
	)

	for name, into := range map[string]*[]byte{
		KeyFile: &credentials.Key, CertificateFile: &credentials.Certificate, RootFile: &credentials.Root,
	} {
		if *into, err = xos.ReadFile(filepath.Join(dir, name)); err != nil {
			return nil, fmt.Errorf("reading the credentials: %w", err)
		}
	}

	return &credentials, nil
}

// Present returns ErrExists, naming the file, when dir holds any of the
// three files.
func Present(dir string) error {
	for _, name := range []string{KeyFile, CertificateFile, RootFile} {
		if _, err := xos.Stat(filepath.Join(dir, name)); err == nil {
			return fmt.Errorf("%w: %s", ErrExists, filepath.Join(dir, name))
		}
	}

	return nil
}

// Reservation is a place made for credentials before they exist: the
// directory, and the file the key will be written into, empty and
// private.
type Reservation struct {
	dir string
	key *filesystem.Pending
}

// Reserve makes dir, by its mode its owner's alone, and, in it, the file
// the key will be written into: empty and its owner's alone before it
// holds anything. The caller ends the reservation with Save, or with
// Discard when no credentials came.
func Reserve(dir string) (*Reservation, error) {
	if err := os.MkdirAll(dir, dirPermissions); err != nil {
		return nil, fmt.Errorf("making %s: %w", dir, err)
	}

	path := filepath.Join(dir, KeyFile)

	key, err := filesystem.Create(path, keyPermissions)
	if err != nil {
		return nil, fmt.Errorf("making a file for %s: %w", path, err)
	}

	return &Reservation{dir: dir, key: key}, nil
}

// Save writes the credentials into the reserved place. The certificate
// and the root go first, atomically; the key is written into the
// reserved file, which then takes the key's name, keeping its mode and
// its access list: the key's file appears last, whole and private.
func (r *Reservation) Save(credentials *leap.Credentials) error {
	for name, data := range map[string][]byte{
		CertificateFile: credentials.Certificate, RootFile: credentials.Root,
	} {
		path := filepath.Join(r.dir, name)
		if err := filesystem.WriteFile(path, data, publicPermissions); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
	}

	path := filepath.Join(r.dir, KeyFile)

	_, err := r.key.Write(credentials.Key)
	if err == nil {
		err = r.key.Commit()
	}

	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}

	return nil
}

// Discard ends a reservation: the reserved file is removed. After Save
// it finds nothing left to do, so it can be deferred.
func (r *Reservation) Discard() {
	_ = r.key.Discard()
}
