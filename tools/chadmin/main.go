// Copyright IBM Corp. All Rights Reserved.
//
// SPDX-License-Identifier: Apache-2.0

// Package main is the entry point for the chadmin CLI. It wires the
// command tree from the chadmin core cli package and delegates execution to
// it; all command logic lives in Chaguar/common/tools/chadmin.
package main

import (
	"fmt"
	"os"

	"github.com/Chaguar/common/common/metadata"
	"github.com/Chaguar/common/tools/chadmin/core/cli"
	"github.com/Chaguar/common/tools/chadmin/core/decode"
	"github.com/Chaguar/common/tools/chadmin/core/follow"
	"github.com/Chaguar/common/tools/chadmin/core/ledger"
	"github.com/Chaguar/common/tools/chadmin/core/modify"
	"github.com/Chaguar/common/tools/chadmin/core/tx"
	"github.com/Chaguar/common/tools/chadmin/core/update"
)

func main() {
	handlers := cli.Handlers{
		Ledger: ledger.New(),
		Decode: decode.New(),
		Update: update.New(),
		Tx:     tx.New(),
		Follow: follow.New(),
		Modify: modify.New(),
	}

	app := cli.New(handlers, metadata.Version)

	if err := app.Run(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "chadmin: %v\n", err)
		os.Exit(1)
	}
}
