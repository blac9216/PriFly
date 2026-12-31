package routes

import "encoding/json"

// Content is all that makes the Route what it is, as it is saved: its account's rules belong to it. When the sign-in ends isn't
// one, so a new sign-in makes no other Route.
func (t Table) Content(id string) []byte {
	under := t.Accounts[t.Routes[id].Account]
	under.Until = nil
	b, _ := json.Marshal(struct {
		Route
		Under Account `json:"under"`
	}{t.Routes[id], under}) // strings and numbers always become JSON
	return b
}

// ID is the Route's ID in PriFly's records.
func (t Table) ID(id string) string { return t.Routes[id].ID }
