package routes

import (
	"context"

	"github.com/blac9216/PriFly/internal/store"
)

// Idle says that no attempt runs on the account. It is a Renewer's Idle, on the published state.
func (c Chooser) Idle(ctx context.Context, v *store.View, account string) (bool, error) {
	all, err := c.running(ctx, v)
	return err == nil && all[account] == 0, err
}

// running counts the attempts that aren't over, by account. One whose Route isn't in the table any more counts for all.
func (c Chooser) running(ctx context.Context, v *store.View) (map[string]int, error) {
	if err := c.Table.Kept(ctx, v); err != nil { // else an attempt might count for another account
		return nil, err
	}
	account := map[string]string{}
	for id, r := range c.Table.Routes {
		account[c.Table.ID(id)] = r.Account
	}
	all, err := v.LiveRoutes(ctx)
	out := map[string]int{}
	for _, route := range all {
		if a, known := account[route]; known {
			out[a]++
			continue
		}
		for a := range c.Table.Accounts {
			out[a]++
		}
	}
	return out, err
}
