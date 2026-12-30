package release

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	archiveFile  = "images.tar"
	manifestFile = "release.json"
)

// Make writes a release into a new folder: the archive, the files and the manifest, for which m says the commit, the
// database change and the tools. It returns the manifest's SHA-256. After an error there is no folder.
func Make(dir string, m Manifest, layouts, files map[string]string) (digest string, err error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			digest, err = "", errors.Join(err, os.RemoveAll(dir))
		}
	}()
	out, err := os.Create(filepath.Join(dir, archiveFile))
	if err != nil {
		return "", err
	}
	m.Schema, m.Files = Schema, map[string]Part{}
	m.Images, m.Archive, err = Pack(out, layouts)
	if err = errors.Join(err, out.Close()); err != nil {
		return "", err
	}
	if len(files) != len(Files) {
		return "", fmt.Errorf("the files are not %q", Files)
	}
	for _, name := range Files {
		b, err := os.ReadFile(files[name])
		if err != nil {
			return "", fmt.Errorf("the file %s: %w", name, err)
		}
		m.Files[name] = Part{sum(b), int64(len(b))}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			return "", err
		}
	}
	b, err := m.Bytes()
	if err != nil {
		return "", err
	}
	return sum(b), os.WriteFile(filepath.Join(dir, manifestFile), b, 0o600)
}
