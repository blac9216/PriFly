package candidate

import (
	"errors"
	"fmt"
)

var (
	// ErrNotYet says that something can't be done as the records are now, and may be later.
	ErrNotYet = errors.New("this can't be done yet")
	// ErrBusy is an ErrNotYet that passes by itself: all that could do it is in use. It says nothing about the work.
	ErrBusy = fmt.Errorf("nothing is free: %w", ErrNotYet)
)
