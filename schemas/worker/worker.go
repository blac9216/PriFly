// Package worker embeds the JSON Schemas of what a Worker sends to Factory.
package worker

import "embed"

// Files holds every schema in this folder, by file name, and the examples, under examples/.
//
//go:embed *.json examples/*.json
var Files embed.FS
