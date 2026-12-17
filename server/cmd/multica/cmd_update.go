package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var updateDownloadTimeout time.Duration = cli.DefaultUpdateDownloadTimeout

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Update multica to the latest version",
	RunE:  runUpdate,
}

func init() {
	updateCmd.Flags().DurationVar(&updateDownloadTimeout, "download-timeout", cli.DefaultUpdateDownloadTimeout, "Maximum time to wait for the release archive download")
	updateCmd.Flags().String("channel", string(cli.ReleaseChannelStable), "Release channel to install: stable (published release) or candidate (latest pre-release build)")
}

func runUpdate(cmd *cobra.Command, _ []string) error {
	if updateDownloadTimeout <= 0 {
		return fmt.Errorf("download timeout must be greater than zero")
	}

	channelName, _ := cmd.Flags().GetString("channel")
	channel, err := cli.ParseReleaseChannel(channelName)
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "Current version: %s (commit: %s, built: %s)\n", version, commit, date)

	// Check the configured release source.
	latest, err := cli.FetchLatestReleaseInChannel(channel)
	if err != nil {
		if channel == cli.ReleaseChannelCandidate {
			return fmt.Errorf("could not find a candidate build: %w", err)
		}
		fmt.Fprintf(os.Stderr, "Warning: could not check latest version: %v\n", err)
	} else {
		latestVer := strings.TrimPrefix(latest.TagName, "v")
		currentVer := strings.TrimPrefix(version, "v")
		if currentVer == latestVer {
			fmt.Fprintln(os.Stderr, "Already up to date.")
			return nil
		}
		if channel == cli.ReleaseChannelCandidate {
			fmt.Fprintf(os.Stderr, "Latest candidate: %s\n\n", latest.TagName)
		} else {
			fmt.Fprintf(os.Stderr, "Latest version:  %s\n\n", latest.TagName)
		}
	}

	// Detect installation method and update accordingly.
	if cli.IsBrewInstall() {
		if channel == cli.ReleaseChannelCandidate {
			return fmt.Errorf("a Homebrew install cannot take a candidate build; install the candidate archive over the CLI instead")
		}
		fmt.Fprintln(os.Stderr, "Updating via Homebrew...")
		output, err := cli.UpdateViaBrew()
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", output)
			return fmt.Errorf("brew upgrade failed: %w\nYou can try manually: brew upgrade multica-ai/tap/multica", err)
		}
		fmt.Fprintln(os.Stderr, "Update complete.")
		return nil
	}

	// Not installed via brew — download the binary from the configured release source.
	if latest == nil {
		return fmt.Errorf("could not determine latest version; check the configured release source")
	}
	targetVersion := latest.TagName
	fmt.Fprintf(os.Stderr, "Downloading %s from the configured release source...\n", targetVersion)
	output, err := cli.UpdateViaDownloadWithTimeout(targetVersion, updateDownloadTimeout)
	if err != nil {
		return fmt.Errorf("update failed: %w", err)
	}
	fmt.Fprintf(os.Stderr, "%s\nUpdate complete.\n", output)
	return nil
}
