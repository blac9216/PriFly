//go:build linux

package launcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Permits is a folder that holds the starts that were allowed. Each one names a container and its attempt, and is used
// at most once. No attempt may reach the folder. Nothing in it is ever changed or removed here: a permit is the file
// named by the container's ID, which holds the attempt's name, and it is used once the same name with ".used" exists.
type Permits string

var (
	ErrNoPermit = errors.New("no permit allows this attempt to start this container")
	ErrUsed     = errors.New("the permit was used before. What came of that start is not known from here")
)

// Grant saves a permit. It can't be given twice, also not once it is used.
func (p Permits) Grant(attempt, id string) error {
	if attempt == "" || !exactID.MatchString(id) {
		return errors.New("a permit needs an attempt and an exact container ID")
	}
	return p.save(id, attempt)
}

// StartOnce starts the container if an unused permit names exactly this attempt and ID. The permit is used from
// before the start is sent, whatever comes of it: after a crash or a lost reply, the start is never sent again.
func (c *Client) StartOnce(ctx context.Context, p Permits, attempt, id string) error {
	if !exactID.MatchString(id) {
		return ErrNoPermit
	}
	switch holder, err := os.ReadFile(filepath.Join(string(p), id)); {
	case errors.Is(err, os.ErrNotExist) || err == nil && (attempt == "" || string(holder) != attempt):
		return ErrNoPermit
	case err != nil:
		return fmt.Errorf("the permits can't be read: %w", err)
	}
	if err := p.save(id+".used", attempt); errors.Is(err, os.ErrExist) {
		return ErrUsed
	} else if err != nil {
		return fmt.Errorf("the use of the permit can't be saved: %w", err)
	}
	return c.Start(ctx, id)
}

// save makes a new file and returns once it is on the disk, with its name. Only one caller can make it.
func (p Permits) save(name, content string) error {
	file, err := os.OpenFile(filepath.Join(string(p), name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(content)
	folder, err2 := os.Open(string(p))
	if err := errors.Join(err, file.Sync(), file.Close(), err2); err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}
