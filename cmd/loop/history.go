package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/shellhistory"
)

// historySyncTimeout bounds a sync, which runs at every prompt: a daemon
// that doesn't answer delays the prompt at most this long.
const historySyncTimeout = 3 * time.Second

func (a *app) newHistoryInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "history:init bash|zsh",
		Short:  "Print the script that shares a terminal's history with its channel's other shells",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			script, err := shellhistory.Script(args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), script)
			return err
		},
	}
}

func (a *app) newHistorySyncCmd() *cobra.Command {
	var req shellhistory.SyncRequest
	cmd := &cobra.Command{
		Use:    "history:sync",
		Short:  "Store a terminal's command and print the ones its channel's other shells ran",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.syncHistory(cmd.Context(), cmd, req)
		},
	}
	cmd.Flags().StringVar(&req.Session, "session", "", "This shell's session id")
	cmd.Flags().Int64Var(&req.After, "after", 0, "The newest history id this shell has")
	cmd.Flags().StringVar(&req.Add, "add", "", "The command this shell just ran")
	return cmd
}

// syncHistory syncs a shell's history: a host shell's session names its
// channel, and a Docker shell's API token its own.
func (a *app) syncHistory(ctx context.Context, cmd *cobra.Command, req shellhistory.SyncRequest) error {
	if req.ChannelID = os.Getenv(shellhistory.EnvChannel); req.ChannelID != "" {
		req.Target = db.ShellHistoryHost
	} else {
		req.Target = db.ShellHistoryDocker
	}
	ctx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), historySyncTimeout)
	defer cancel()
	resp, err := shellhistory.Sync(ctx, a.apiClient, cmp.Or(os.Getenv("LOOP_API_URL"), a.resolveAPIURL()), req)
	if err != nil {
		return err
	}
	return shellhistory.WriteRecords(cmd.OutOrStdout(), resp)
}
