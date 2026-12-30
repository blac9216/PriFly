package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/blac9216/PriFly/internal/storage"
)

// ErrFolder says that the folder for releases can't be used. It may be that another run is using it.
var ErrFolder = errors.New("the folder for releases can't be used")

var checkedHook = func() {} // replaced only by tests: between the check and the name

func folder(err error) error {
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrFolder, err)
	}
	return err
}

// Install brings the release with this manifest into a folder below dir that is named by its digest. That folder is there
// only when all of it is. If it is there already, all of it is checked, and it is fetched again only if that fails. dir
// belongs to one run at a time, from before that first check until the folder has its name: another run on this machine
// is refused with ErrFolder and touches nothing. The claim ends with the process, so a run that was killed holds none.
func Install(ctx context.Context, t storage.Transport, digest, dir string) (Manifest, error) {
	if !digestForm.MatchString(digest) {
		return Manifest{}, fmt.Errorf("%w: a release is named by the SHA-256 of its manifest", ErrNotIt)
	}
	d, err := os.Open(dir)
	if err != nil {
		return Manifest{}, folder(err)
	}
	defer d.Close()
	if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return Manifest{}, folder(fmt.Errorf("claiming it for this run: %w", err))
	}
	at := filepath.Join(dir, digest)
	if m, err := Check(at, digest); err == nil {
		return m, nil
	}
	b, err := storage.Read(ctx, t, Prefix+digest, manifestMost)
	if err != nil {
		return Manifest{}, err
	}
	m, err := Parse(b, digest)
	if err != nil {
		return m, err
	}
	next := at + ".new" // of a run that was killed, if it is there
	if err := errors.Join(os.RemoveAll(next), os.Mkdir(next, 0o700)); err != nil {
		return Manifest{}, folder(err)
	}
	err = m.each(func(name string, parts []Part, _ string) error {
		f, err := os.OpenFile(filepath.Join(next, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return folder(err)
		}
		defer f.Close()
		for _, p := range parts {
			b, err := get(ctx, t, p)
			if err != nil {
				return err
			} else if _, err := f.Write(b); err != nil {
				return folder(err)
			}
		}
		return folder(errors.Join(f.Sync(), f.Close()))
	})
	if err == nil {
		err = folder(os.WriteFile(filepath.Join(next, manifestFile), b, 0o600))
	}
	if err == nil {
		m, err = Check(next, digest)
	}
	if err == nil {
		checkedHook()
		err = folder(errors.Join(os.RemoveAll(at), os.Rename(next, at)))
	}
	if err != nil {
		return Manifest{}, errors.Join(err, os.RemoveAll(next))
	}
	return m, nil
}

// each goes through the release's files, with the parts and the digest of each.
func (m Manifest) each(do func(name string, parts []Part, digest string) error) error {
	err := do(archiveFile, m.Archive.Parts, m.Archive.SHA256)
	for _, name := range slices.Sorted(maps.Keys(m.Files)) {
		if err == nil {
			err = do(name, []Part{m.Files[name]}, m.Files[name].SHA256)
		}
	}
	return err
}

// Check reads all of the release in dir, and says whether it is the one with this digest.
func Check(dir, digest string) (Manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, manifestFile))
	if err != nil {
		return Manifest{}, folder(err)
	}
	m, err := Parse(b, digest)
	if err != nil {
		return m, err
	}
	err = m.each(func(name string, _ []Part, want string) error {
		sum := sha256.New()
		if err := read(filepath.Join(dir, name), func(f io.Reader) error { _, err := io.Copy(sum, f); return err }); err != nil {
			return folder(err)
		} else if hex.EncodeToString(sum.Sum(nil)) != want {
			return fmt.Errorf("%w: %s holds other bytes", ErrNotIt, name)
		}
		return nil
	})
	if err != nil {
		return Manifest{}, err
	}
	return m, nil
}
