package replica

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

var (
	// ErrDoubt says that the image or a file that it needs is not what it must be. The image is gone, and only a new one,
	// restored from the published position, may take its place. Only a Broken file that Follow meets leaves it.
	ErrDoubt = errors.New("the verifier image is discarded")
)

// Broken is ErrDoubt about the file of one position alone: it is missing, or it is not what its name says.
type Broken struct {
	At  uint64
	Err error
}

func (b *Broken) Error() string {
	return fmt.Sprintf("the replica file of position %d: %v", b.At, b.Err)
}
func (b *Broken) Unwrap() []error { return []error{ErrDoubt, b.Err} }

// Image is the verifier image: a database file that only Advance writes. It is what the storage holds at position At, and
// SHA256 is the digest that was recorded for it there.
type Image struct {
	Path   string
	At     uint64
	SHA256 string

	files map[string]*file // read and checked, and not applied yet, by their names
	whole bool             // Follow alone sets it: the digest at the end decides, so nothing else does
}

// Advance brings the image to position to, by the files that t reads below prefix, and has check look at it there. Every
// file is read and checked before the first page is written. ErrDoubt means that the image is gone. After any other
// error it is as it was, and no file that was read and passed is read again: calling again goes on from there.
//
// Litestream stores every page of the local file when it can't prove continuity, so local damage would pass every check of
// a file. After such a file every row is compared with the image before it, and ErrMismatch says that one is wrong. An image
// that began as an empty file has nothing to compare with: its caller has.
func (im *Image) Advance(ctx context.Context, t storage.Transport, prefix string, to uint64, check func(*store.View) error) (err error) {
	defer func() {
		if errors.Is(err, ErrDoubt) && !(im.whole && errors.As(err, new(*Broken))) { // then the image is still good
			err = errors.Join(err, im.Discard())
		}
	}()
	if got, err := plain(im.Path); err != nil || got != im.SHA256 {
		return fmt.Errorf("%w: its digest is %q, not the recorded %q (%v)", ErrDoubt, got, im.SHA256, err)
	} else if to < im.At {
		return fmt.Errorf("%w: the storage is at position %d, before the image's %d", ErrDoubt, to, im.At)
	}
	if im.files == nil {
		im.files = map[string]*file{}
	}
	var files []*file
	for at := im.At + 1; at <= to; at++ {
		key := fmt.Sprintf("%s0000/%016x-%016x.ltx", prefix, at, at)
		if f := im.files[key]; f != nil {
			files = append(files, f)
			continue
		}
		b, err := storage.Read(ctx, t, key, r2transport.Largest)
		if errors.Is(err, storage.ErrMissing) {
			return &Broken{at, err}
		} else if err != nil {
			return err
		}
		f, err := decode(b)
		if err != nil {
			return &Broken{at, fmt.Errorf("%s: %w", key, err)}
		} else if uint64(f.MinTXID) != at || uint64(f.MaxTXID) != at || f.PageSize != pageSize {
			return &Broken{at, fmt.Errorf("%s holds positions %s to %s, with pages of %d bytes", key, f.MinTXID, f.MaxTXID, f.PageSize)}
		}
		im.files[key], files = f, append(files, f)
	}
	old := ""
	if im.At > 0 && !im.whole && slices.ContainsFunc(files, func(f *file) bool { return len(f.pages) >= int(f.Commit) }) {
		old = im.Path + ".old"
		defer os.Remove(old)
		if err := duplicate(im.Path, old); err != nil {
			return err
		}
	}
	if err := im.set(context.WithoutCancel(ctx), files, old, check); errors.Is(err, errBack) {
		return fmt.Errorf("position %d has a file with the whole database: %w", to, err)
	} else if err != nil {
		return fmt.Errorf("%w: at position %d: %w", ErrDoubt, to, err)
	}
	sum, err := plain(im.Path)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDoubt, err)
	}
	im.At, im.SHA256, im.files = to, sum, nil
	return nil
}

// Discard takes the image away, and what SQLite may have left beside it. The next use needs a Seed.
func (im *Image) Discard() (err error) {
	for _, name := range []string{"", "-wal", "-shm", "-journal", ".old"} { // nothing may stay for the next image
		if e := os.Remove(im.Path + name); !errors.Is(e, os.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	*im = Image{Path: im.Path}
	return err
}

// errBack says that the image from before is in its place again.
var errBack = errors.New("the image is as it was before")

// set writes the files' pages and looks at the image then, also beside old, if there is one. Once it has begun, only its
// end or errBack leaves an image.
func (im *Image) set(ctx context.Context, files []*file, old string, check func(*store.View) error) error {
	if err := im.apply(files); err != nil || im.whole {
		return err
	}
	if old != "" {
		if err := store.Grew(ctx, old, im.Path); err != nil {
			if errors.Is(err, store.ErrDiffers) {
				err = fmt.Errorf("%w: %w", ErrMismatch, err)
			}
			if e := os.Rename(old, im.Path); e != nil {
				return errors.Join(err, e)
			}
			return fmt.Errorf("%w: %w", errBack, err)
		}
	}
	v, err := store.OpenImage(ctx, im.Path)
	if err != nil {
		return err
	}
	return errors.Join(check(v), v.Close())
}

func (im *Image) apply(files []*file) error {
	f, err := os.OpenFile(im.Path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	for _, d := range files {
		for n, page := range d.pages {
			_, e := f.WriteAt(page, int64(n-1)*pageSize)
			err = errors.Join(err, e)
		}
		err = errors.Join(err, f.Truncate(int64(d.Commit)*pageSize))
	}
	return errors.Join(err, f.Close())
}

// plain is the digest of a plain file. Beside a link, SQLite would look for a log where the link points to.
func plain(path string) (string, error) {
	if i, err := os.Lstat(path); err != nil || !i.Mode().IsRegular() {
		return "", fmt.Errorf("%s is no plain file (%v)", path, err)
	}
	return digest(path)
}

func duplicate(from, to string) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	t, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(t, f)
	return errors.Join(err, t.Close())
}
