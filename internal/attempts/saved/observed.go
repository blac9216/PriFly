package saved

import (
	"encoding/json"
	"errors"
	"time"
)

// ErrNoAttempt says that no such attempt is published.
var ErrNoAttempt = errors.New("no such attempt")

// Observed is one attempt: what is saved of it, and beside that what one look showed, which is saved nowhere.
type Observed struct {
	Attempt   string    `json:"attempt"`
	Item      string    `json:"work_item,omitempty"`
	Role      string    `json:"role"`
	State     string    `json:"state"`
	Step      string    `json:"step,omitempty"` // of its launch
	Cancelled string    `json:"cancelled,omitempty"`
	Result    string    `json:"result,omitempty"` // only once its end is proved and saved
	Started   time.Time `json:"started,omitzero"`

	Container string          `json:"container,omitempty"`
	Pane      string          `json:"pane,omitempty"`
	Progress  json.RawMessage `json:"progress,omitempty"` // the last one since the controller started
	Told      time.Time       `json:"told,omitzero"`      // when it came
	Saving    string          `json:"saving,omitempty"`   // whether its work is saved
	Waits     string          `json:"waits,omitempty"`    // why its end isn't proved
	Shows     string          `json:"shows,omitempty"`    // the end of its terminal, which its own programs wrote
	Cut       bool            `json:"cut,omitempty"`
}
