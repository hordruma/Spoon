// SPDX-License-Identifier: Apache-2.0

// Command spoon is the Spoon CLI entrypoint (IMPLEMENTATION_PLAN §2). It is a
// thin shell over internal/ui/cli, which in turn drives internal/engine.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/hordruma/spoon/internal/ui/cli"
)

func main() {
	// A signal-aware context lets Ctrl-C (and SIGTERM) cancel an in-flight agent
	// run cleanly: the engine loop and the workspace tools all check ctx, so the
	// process stops at the next boundary instead of only on a hard kill.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := cli.NewRootCmd().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "spoon:", err)
		os.Exit(1)
	}
}
