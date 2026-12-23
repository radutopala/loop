package main

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"
)

// newVerifyImageCmd checks a base image for scripts/base-images.sh, the way
// the daemon checks the ones it pulls.
func (a *app) newVerifyImageCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "verify-image <digest>",
		Short:  "Check that a base image was published by Loop's own CI (internal; run by scripts/base-images.sh)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := a.sys.UserHomeDir()
			if err != nil {
				return fmt.Errorf("getting the home directory: %w", err)
			}
			return a.newImageVerifier(filepath.Join(home, ".loop", "sigstore")).Verify(cmd.Context(), args[0])
		},
	}
}
