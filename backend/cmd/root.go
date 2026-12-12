// Package cmd holds the engine's run modes as cobra commands.
package cmd

import (
	"log/slog"
	"os"

	"github.com/spf13/cobra"
)

// Execute runs the command line and exits non-zero when the command fails.
func Execute() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	root := &cobra.Command{
		Use:   "alertengine",
		Short: "Alert engine for Twelve Data market data",
		// Errors are logged below as JSON, like every other line.
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newServeCmd(logger))
	root.AddCommand(newLoadtestCmd(logger))

	if err := root.Execute(); err != nil {
		logger.Error("command failed", "error", err.Error())
		os.Exit(1)
	}
}
