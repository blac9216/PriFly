// Package pilot is what PriFly and the program in Pilot's container agree on.
package pilot

// Start is start.json among what Pilot is given: which AI tool becomes Pilot, and what that needs.
type Start struct {
	Argv  []string          `json:"argv"`
	Env   []string          `json:"env"`
	Files map[string]string `json:"files"` // by their place under HOME
}

// Address is where the AI tool finds its model: a port of its own container. What comes there goes to the socket
// "model" among what Pilot is given. It finds PriFly at the socket "work" beside that, without a port.
const Address = "127.0.0.1:19100"
