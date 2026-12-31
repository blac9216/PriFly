package candidate

import "errors"

// ErrNotYet says that something can't be done as the records are now, and may be later.
var ErrNotYet = errors.New("this can't be done yet")
