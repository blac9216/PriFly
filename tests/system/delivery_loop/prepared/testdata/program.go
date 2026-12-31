//go:build linux

// This program uses the prepared work as a command does, without a running test. Its arguments are two new folders: of the
// repository and of the plan.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/blac9216/PriFly/tests/system/delivery_loop/prepared"
)

func main() {
	commit, err := prepared.Repository(os.Args[1], prepared.First)
	hub, e := prepared.Open(os.Args[1])
	if err = errors.Join(err, e); err == nil {
		defer hub.Stop()
		err = prepared.Plan(os.Args[2], "prj_00000000000000000000000000000001", "one/two", commit, nil)
	}
	fmt.Println(commit, err)
}
