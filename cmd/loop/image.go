package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/radutopala/loop/internal/events"
)

func (a *app) newImageRebuildCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "image:rebuild",
		Aliases: []string{"i:rebuild", "i:r"},
		Short:   "Rebuild the Docker agent image and the project images on it",
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			apiURL := a.resolveAPIURL()

			_, _ = fmt.Fprintln(out, "Starting image rebuild...")
			resp, err := a.apiClient.Post(apiURL+"/api/image/rebuild", "application/json", nil)
			if err != nil {
				return fmt.Errorf("calling rebuild API: %w", err)
			}
			resp.Body.Close()
			if resp.StatusCode == http.StatusConflict {
				return fmt.Errorf("a build is already in progress")
			}
			if resp.StatusCode != http.StatusAccepted {
				return fmt.Errorf("rebuild failed: %s", resp.Status)
			}

			// Poll until the agent image and the project images rebuilt
			// on it, which go on after State says "completed", are built.
			for {
				time.Sleep(2 * time.Second)
				status, err := a.fetchImageStatus(apiURL)
				if err != nil {
					return err
				}
				switch {
				case status.Status.State == "building":
					_, _ = fmt.Fprintf(out, "  building (%s)...\n", status.Status.Phase)
				case status.Status.State == "failed":
					return fmt.Errorf("build failed: %s", status.Status.Error)
				case len(status.Status.Images) > 0:
					_, _ = fmt.Fprintf(out, "  building %s...\n", strings.Join(status.Status.Images, ", "))
				default:
					_, _ = fmt.Fprintf(out, "Done. loop=%s claude=%s\n", status.Versions.LoopVersion, status.Versions.ClaudeVersion)
					if n := len(status.Status.Failed); n > 0 {
						printFailedImages(out, status.Status.Failed)
						return fmt.Errorf("project images that failed to build: %d", n)
					}
					return nil
				}
			}
		},
	}
}

func (a *app) newImageStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "image:status",
		Aliases: []string{"i:status", "i:s"},
		Short:   "Show Docker agent image status and versions",
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			apiURL := a.resolveAPIURL()

			status, err := a.fetchImageStatus(apiURL)
			if err != nil {
				return err
			}

			_, _ = fmt.Fprintf(out, "Status: %s\n", status.Status.State)
			if status.Versions.LoopVersion != "" {
				_, _ = fmt.Fprintf(out, "  Loop version:   %s\n", status.Versions.LoopVersion)
			}
			if status.Versions.ClaudeVersion != "" {
				_, _ = fmt.Fprintf(out, "  Claude version: %s\n", status.Versions.ClaudeVersion)
			}
			if status.Versions.BuiltAt != "" {
				_, _ = fmt.Fprintf(out, "  Built at:       %s\n", status.Versions.BuiltAt)
			}
			if status.UpdateAvailable != nil {
				_, _ = fmt.Fprintf(out, "  Update:         %s -> %s (%s)\n",
					status.UpdateAvailable.CurrentVersion,
					status.UpdateAvailable.LatestVersion,
					status.UpdateAvailable.Component)
			}
			printFailedImages(out, status.Status.Failed)
			return nil
		},
	}
}

// printFailedImages lists the project images whose last build failed, each
// with why.
func printFailedImages(out io.Writer, failed []events.ImageBuildFailure) {
	for _, f := range failed {
		_, _ = fmt.Fprintf(out, "Failed to build %s:\n    %s\n", f.Image, strings.ReplaceAll(f.Reason, "\n", "\n    "))
	}
}

type imageStatusJSON struct {
	Status struct {
		State string `json:"state"`
		Phase string `json:"phase"`
		Error string `json:"error"`
		// Images are the images being built, Failed the project images
		// whose last build failed.
		Images []string                   `json:"images"`
		Failed []events.ImageBuildFailure `json:"failed"`
	} `json:"status"`
	Versions struct {
		LoopVersion   string `json:"loop_version"`
		ClaudeVersion string `json:"claude_version"`
		BuiltAt       string `json:"built_at"`
	} `json:"versions"`
	UpdateAvailable *struct {
		CurrentVersion string `json:"current_version"`
		LatestVersion  string `json:"latest_version"`
		Component      string `json:"component"`
	} `json:"update_available"`
}

func (a *app) resolveAPIURL() string {
	cfg, err := a.configLoad()
	if err != nil {
		return "http://localhost:8222"
	}
	addr := cfg.APIAddr
	if addr == "" {
		addr = ":8222"
	}
	if addr[0] == ':' {
		return "http://localhost" + addr
	}
	return "http://" + addr
}

func (a *app) fetchImageStatus(apiURL string) (*imageStatusJSON, error) {
	resp, err := a.apiClient.Get(apiURL + "/api/image/status")
	if err != nil {
		return nil, fmt.Errorf("calling image status API: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("image status failed: %s — %s", resp.Status, string(body))
	}
	var status imageStatusJSON
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return nil, fmt.Errorf("parsing image status: %w", err)
	}
	return &status, nil
}
