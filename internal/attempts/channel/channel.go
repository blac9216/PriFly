// Package channel carries the messages of one Worker Attempt over a socket of its own.
// prifly-worker uses it too, so it must not import internal/store or a database driver.
package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
)

// maxFrame bounds a request and a reply. A message of the largest size fits, in base64.
const maxFrame = attempts.MaxMessageBytes*4/3 + 1024

// Credentials is the attempt's read-only file: its secret, and what every message repeats. Only
// the secret is secret.
type Credentials struct {
	Secret   []byte            `json:"secret"`
	Identity attempts.Identity `json:"identity"`
}

// WriteCredentials makes the file credentials in the attempt's folder below base, from the secret
// and the values given to attempts.Bind. Any user may read it, because the attempt has a user of
// its own and this process can't give files away: folder keeps others out.
func WriteCredentials(base, attempt string, s attempts.Secret, who attempts.Identity) error {
	if who.Attempt != attempt {
		return errors.New("the identity is another attempt's")
	}
	b, _ := json.Marshal(Credentials{s.Bytes(), who}) // can't fail for these types
	return put(base, attempt, "credentials", b)
}

// Give puts a file for the attempt to read beside its credentials, by the same rule. It is never written over.
func Give(base, attempt, name string, b []byte) error {
	if plain(name) != nil || name == "credentials" || name == "socket" {
		return fmt.Errorf("%q can't be the name of a file that is given", name)
	}
	return put(base, attempt, name, b)
}

func put(base, attempt, name string, b []byte) error {
	dir, err := folder(base, attempt)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o400)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Chmod(0o444), f.Sync(), f.Close()); err != nil {
		os.Remove(path)
	}
	return err
}

// Forget removes the attempt's folder below base, with its socket and its credentials. It may be gone already.
func Forget(base, attempt string) error {
	if err := plain(attempt); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(base, attempt))
}

// plain refuses an attempt that is no plain name. It could open base itself, or a folder above it.
func plain(attempt string) error {
	if !filepath.IsLocal(attempt) || filepath.Base(attempt) != attempt || attempt == "." {
		return fmt.Errorf("%q is not an attempt's name", attempt)
	}
	return nil
}

// folder makes the attempt's folder below base, if it isn't there. Only this process's user may
// enter base. Any user can enter the folder where it is mounted, which is in the attempt alone.
func folder(base, attempt string) (dir string, err error) {
	if err := plain(attempt); err != nil {
		return "", err
	}
	if i, err := os.Lstat(base); err != nil || !i.IsDir() || i.Mode().Perm()&0o077 != 0 {
		return "", errors.Join(fmt.Errorf("%s is not a private folder", base), err)
	}
	dir = filepath.Join(base, attempt)
	if err := os.Mkdir(dir, 0o755); err != nil && !os.IsExist(err) {
		return "", err
	}
	return dir, os.Chmod(dir, 0o755) // whatever the umask
}

// ReadCredentials reads the file at path.
func ReadCredentials(path string) (c Credentials, err error) {
	b, err := os.ReadFile(path)
	if err == nil && (json.Unmarshal(b, &c) != nil || len(c.Secret) == 0 || c.Identity.Attempt == "") {
		err = errors.New("the credentials file is broken") // no detail: it could quote the secret
	}
	return c, err
}

// Request is one message.
type Request struct {
	Secret  []byte `json:"secret"`
	Message []byte `json:"message,omitempty"` // its exact bytes
	Status  string `json:"status,omitempty"`  // or the command ID of an earlier message, to ask about it
}

// Response is the answer to one request. NotKnown is no receipt: the message was neither refused
// nor is it known to have arrived. The sender sends the same bytes again.
type Response struct {
	*attempts.Reply
	NotKnown bool `json:"not_known,omitempty"`
}

// Ask sends one request to the socket at path. A reply without a known outcome is an error. After one, nothing is known.
func Ask(ctx context.Context, path string, q Request) (r Response, err error) {
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return r, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if err := json.NewEncoder(c).Encode(q); err != nil {
		return r, err
	}
	if err := read(c, &r); err != nil || (r.Reply == nil) != r.NotKnown || r.Reply != nil && !slices.Contains([]attempts.Outcome{attempts.Released, attempts.Rejected, attempts.Unresolved}, r.Outcome) {
		return Response{}, errors.Join(errors.New("no usable answer"), err)
	}
	return r, nil
}

// read reads one JSON value into v. One that is longer than maxFrame is cut, which is an error.
func read(c io.Reader, v any) error {
	return json.NewDecoder(io.LimitReader(c, maxFrame)).Decode(v)
}

// Listen makes the socket in the attempt's folder below base. Any user can use it from inside.
func Listen(base, attempt string) (net.Listener, error) {
	dir, err := folder(base, attempt)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "socket")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) { // left by an earlier process
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// connections is how many are answered at once. Others wait for their turn.
const connections = 16

// Serve answers requests until l is closed, and returns once each has its answer. A request has
// readFor to arrive, and its answer answerIn. When answer says that it can't answer, the sender
// gets nothing: it knows nothing then, and sends the same again. When a connection can't be taken,
// for example because too many files are open, it goes on trying.
func Serve(l net.Listener, readFor, answerIn time.Duration, answer func(context.Context, Request) (Response, bool)) error {
	turns, all := make(chan struct{}, connections), sync.WaitGroup{}
	defer all.Wait()
	for {
		turns <- struct{}{}
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return err
		} else if err != nil {
			<-turns
			time.Sleep(10 * time.Millisecond)
			continue
		}
		all.Go(func() {
			defer func() { <-turns }()
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(readFor))
			var q Request
			if read(c, &q) != nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), answerIn)
			defer cancel()
			if r, ok := answer(ctx, q); ok {
				json.NewEncoder(c).Encode(r) // never waits for a slow sender: it fits what the system holds
			}
		})
	}
}
