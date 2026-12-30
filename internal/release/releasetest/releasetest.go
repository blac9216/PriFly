// Package releasetest makes what a small release is made of, for tests.
package releasetest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/blac9216/PriFly/internal/release"
)

// Layouts writes an image of one small layer for each service, as buildx does, and the files.
func Layouts(t *testing.T) (images, files string) {
	t.Helper()
	images, files = t.TempDir(), t.TempDir()
	write := func(path string, b []byte) {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, b, 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	for _, service := range release.Services {
		put := func(v any) map[string]any {
			b, _ := json.Marshal(v)
			sum := sha256.Sum256(b)
			write(filepath.Join(images, service, "blobs/sha256", hex.EncodeToString(sum[:])), b)
			return map[string]any{"mediaType": "application/vnd.oci.image.manifest.v1+json", "digest": "sha256:" + hex.EncodeToString(sum[:]), "size": len(b)}
		}
		image := put(map[string]any{"schemaVersion": 2, "config": put(map[string]any{"os": "linux", "architecture": "amd64", "for": service}), "layers": []any{put(service)}})
		b, _ := json.Marshal(map[string]any{"manifests": []any{image}})
		write(filepath.Join(images, service, "index.json"), b)
	}
	for _, f := range release.Files {
		write(filepath.Join(files, f), []byte(f))
	}
	return images, files
}
