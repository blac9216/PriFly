package publication

// Receipt says what was proved of a group, from what, and with which tools. The coordination record carries it, so nothing
// about a proof is written into the database that it proves.
type Receipt struct {
	Kind    string   `json:"kind"` // INCREMENTAL: from the position before. FULL is a lineage's first
	Lineage string   `json:"lineage"`
	TXID    string   `json:"txid"`
	First   int64    `json:"first_sequence"`
	Last    int64    `json:"last_sequence"`
	Members []Member `json:"members"`
	Image   string   `json:"image_sha256"`
	Tools   Tools    `json:"tools"`
}

// Member is one command of a group, and the digest of its stored result. Its sequence is First plus its place in Members.
type Member struct {
	Command string `json:"command_id"`
	Result  string `json:"result_sha256"`
}

// Tools are the programs and the settings that a proof rests on.
type Tools struct {
	Litestream string `json:"litestream_sha256"`
	Config     string `json:"configuration_sha256"`
	Reader     string `json:"reader"`
}
