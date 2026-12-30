package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/radutopala/loop/internal/logging"
	"github.com/radutopala/loop/internal/mcpbrowser"
)

func (a *app) newMCPBrowserCmd() *cobra.Command {
	var logPath string
	var apiURL string
	var channelID string
	var devTools bool

	cmd := &cobra.Command{
		Use:   "mcp-browser",
		Short: "Run as an MCP server for browser automation via the host API",
		RunE: func(_ *cobra.Command, _ []string) error {
			return a.runMCPBrowser(apiURL, channelID, logPath, func(apiURL, channelID string, logger *slog.Logger) *mcpbrowser.Server {
				srv := mcpbrowser.New(apiURL, channelID, logger)
				if devTools {
					srv.EnableDevTools()
				}
				return srv
			})
		},
	}

	cmd.Flags().StringVar(&apiURL, "api-url", "", "Host API URL for browser actions")
	cmd.Flags().StringVar(&channelID, "channel-id", "", "Channel ID for browser actions")
	cmd.Flags().StringVar(&logPath, "log", ".loop/mcp-browser.log", "Path to MCP log file")
	cmd.Flags().BoolVar(&devTools, "devtools", false, "Add the tools that read cookies, headers and storage and send raw CDP")

	return cmd
}

func (a *app) runMCPBrowser(apiURL, channelID, logPath string, newServer func(string, string, *slog.Logger) *mcpbrowser.Server) (err error) {
	f, err := a.openLogFile(logPath)
	if err != nil {
		return fmt.Errorf("opening mcp-browser log: %w", err)
	}
	defer func() { err = closeLogFile(f, "mcp-browser", err) }()

	logLevel, logFormat := "info", "text"
	cfg, cfgErr := a.configLoad()
	if cfgErr == nil {
		logLevel = cfg.LogLevel
		logFormat = cfg.LogFormat
	}

	logger := logging.NewLoggerWithWriter(logLevel, logFormat, f)
	srv := newServer(apiURL, channelID, logger)
	return srv.Run(context.Background(), &mcp.StdioTransport{})
}
