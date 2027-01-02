//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/store"
)

// Later says whether record a was saved after record b. Their IDs are random, and say nothing about that. It is for records
// that never change, such as candidates and certificates, and that were saved by different commands.
func Later(ctx context.Context, v *store.View, a, b store.Ref) (bool, error) {
	var at [2]struct {
		Provenance struct {
			Sequence int64 `json:"application_sequence"`
		}
	}
	for i, r := range []store.Ref{a, b} {
		raw, err := v.Revision(ctx, r)
		if err = errors.Join(err, json.Unmarshal(raw, &at[i])); err != nil {
			return false, fmt.Errorf("%s: %w", r.ID, err)
		}
	}
	return at[0].Provenance.Sequence > at[1].Provenance.Sequence, nil
}
