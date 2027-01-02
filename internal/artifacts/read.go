package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/blac9216/PriFly/internal/storage"
)

// Read gives back the artifact with a digest and a size, as a record states both, or no byte of it. storage.ErrMissing
// says that nothing is stored for it, and storage.ErrOtherBytes that something else is: neither ends by itself. Any other
// error says only that the storage can't be asked now. It sets aside what the repeated read may take, and waits for that.
func Read(ctx context.Context, grants Grants, prefix, digest string, size int64) ([]byte, error) {
	if size < 0 || size > Largest {
		return nil, fmt.Errorf("artifact %s: %w, because none has %d", digest, storage.ErrOtherBytes, size)
	}
	r, err := grants.Reserve(ctx, 0, 0, storage.Sends)
	if err != nil {
		return nil, err
	}
	defer r.Release()
	b, err := storage.Read(ctx, r, prefix+digest, size+1) // one more, to see a longer one
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(b); int64(len(b)) != size || hex.EncodeToString(sum[:]) != digest {
		return nil, fmt.Errorf("artifact %s: %w", digest, storage.ErrOtherBytes)
	}
	return b, nil
}
