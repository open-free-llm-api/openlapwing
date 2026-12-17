package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/gateway"
	"github.com/open-free-llm-api/lapwing/internal/server"
	"github.com/open-free-llm-api/lapwing/internal/updater"
)

type upgradeRunOptions struct {
	CheckOnly      bool
	Force          bool
	ConfigPath     string
	ExecutablePath string // optional override for tests
	GOOS           string // optional override for tests
	GOARCH         string // optional override for tests
	PrimaryClient  *http.Client
	DirectClient   *http.Client
	Stdout         io.Writer
	SkipPortProbe  bool
}

func runUpgradeCommand(args []string) error {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	checkOnly := fs.Bool("check", false, "Check for updates without downloading or installing")
	force := fs.Bool("force", false, "Install the latest official release even on dev or same version")
	configPath := fs.String("c", "config.toml", "Path to config.toml")
	configPathLong := fs.String("config", "", "Path to config.toml")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s upgrade [options]\n\nOptions:\n", os.Args[0])
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	targetConfig := *configPath
	if *configPathLong != "" {
		targetConfig = *configPathLong
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var primaryClient, directClient *http.Client
	resolvedCfgPath := config.ResolveConfigPath(targetConfig)
	if cfg, err := config.LoadConfig(resolvedCfgPath); err == nil && cfg != nil && strings.TrimSpace(cfg.ProxyURL) != "" {
		primaryClient = &http.Client{
			Transport: config.NewDynamicTransport(cfg.ProxyURL),
		}
		directClient = &http.Client{
			Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:   8 * time.Second,
					KeepAlive: 15 * time.Second,
				}).DialContext,
				TLSHandshakeTimeout:   8 * time.Second,
				ResponseHeaderTimeout: 10 * time.Second,
				DisableKeepAlives:     true,
			},
		}
	}

	return executeCLIUpgrade(ctx, upgradeRunOptions{
		CheckOnly:     *checkOnly,
		Force:         *force,
		ConfigPath:    resolvedCfgPath,
		PrimaryClient: primaryClient,
		DirectClient:  directClient,
		Stdout:        os.Stdout,
	})
}

func executeCLIUpgrade(ctx context.Context, opts upgradeRunOptions) error {
	out := opts.Stdout
	if out == nil {
		out = os.Stdout
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}

	currentVer := strings.TrimPrefix(strings.TrimSpace(server.Version), "v")
	if currentVer == "" {
		currentVer = "0.1.0"
	}

	support := updater.DetectSupport(updater.DetectOptions{
		AppMode:        "cli",
		AllowCLIWebUI:  true,
		CurrentVersion: currentVer,
		AllowDev:       opts.Force || opts.CheckOnly,
		ExecutablePath: opts.ExecutablePath,
		GOOS:           goos,
		GOARCH:         goarch,
	})
	if !opts.CheckOnly && !support.Supported {
		return errors.New(formatCLIUnsupportedReason(support))
	}

	fmt.Fprintf(out, "Checking for OpenLapwing updates (current: v%s, %s/%s)...\n", currentVer, goos, goarch)
	meta, err := server.FetchLatestReleaseForCLI(ctx, opts.PrimaryClient, opts.DirectClient, currentVer)
	if err != nil {
		return fmt.Errorf("check latest release: %w", err)
	}

	hasUpdate := server.IsNewerReleaseVersion(currentVer, meta.Version)
	if !hasUpdate && !opts.Force {
		fmt.Fprintf(out, "Already up to date (v%s).\n", currentVer)
		return nil
	}

	if hasUpdate {
		fmt.Fprintf(out, "New version available: v%s -> v%s\n", currentVer, meta.Version)
	} else {
		fmt.Fprintf(out, "Reinstalling latest release v%s (current: v%s)\n", meta.Version, currentVer)
	}
	if meta.ReleaseURL != "" {
		fmt.Fprintf(out, "Release notes: %s\n", meta.ReleaseURL)
	}

	if opts.CheckOnly {
		if !support.Supported {
			fmt.Fprintf(out, "Note: %s\n", formatCLIUnsupportedReason(support))
		} else {
			fmt.Fprintln(out, "Run `lapwing upgrade` to download and install.")
		}
		return nil
	}

	target, err := server.ResolveReleaseTargetForMode(meta, "cli", goos, goarch)
	if err != nil {
		return err
	}

	var progressPrinted bool
	dlOpts := updater.DownloadOptions{
		Client:          opts.PrimaryClient,
		FallbackClient:  opts.DirectClient,
		UserAgent:       "OpenLapwing-CLI/" + currentVer,
		AllowCustomHost: target.AllowCustomHost,
		ExpectedSize:    target.AssetSize,
		OnPhase: func(phase updater.Phase) {
			if progressPrinted && phase != updater.PhaseDownloading {
				fmt.Fprintln(out)
				progressPrinted = false
			}
			switch phase {
			case updater.PhaseDownloading:
				fmt.Fprintf(out, "Downloading %s...\n", target.AssetName)
			case updater.PhaseVerifying:
				fmt.Fprintln(out, "Verifying SHA-256 checksum...")
			case updater.PhaseApplying:
				fmt.Fprintf(out, "Replacing %s...\n", support.TargetPath)
			}
		},
		OnProgress: func(p updater.ProgressUpdate) {
			progressPrinted = true
			renderCLIProgress(out, p)
		},
	}

	if err := updater.ReplaceSelfBinary(ctx, support.TargetPath, target, dlOpts); err != nil {
		if progressPrinted {
			fmt.Fprintln(out)
		}
		return err
	}
	if progressPrinted {
		fmt.Fprintln(out)
	}

	fmt.Fprintf(out, "Successfully upgraded OpenLapwing to v%s (%s).\n", meta.Version, support.TargetPath)

	if !opts.SkipPortProbe {
		if runningVer, port, running := gateway.ProbeRunningGatewayVersion(opts.ConfigPath); running {
			if runningVer == "" {
				runningVer = currentVer
			}
			fmt.Fprintf(out, "Note: an OpenLapwing gateway (v%s) is currently running on port %d.\n", strings.TrimPrefix(runningVer, "v"), port)
			fmt.Fprintln(out, "Restart that service or process to activate the new version.")
		}
	}
	return nil
}

func formatCLIUnsupportedReason(info updater.SupportInfo) string {
	switch info.Reason {
	case updater.ReasonDocker:
		return "running inside a container; update by pulling the latest Docker image instead"
	case updater.ReasonPackageManager:
		return fmt.Sprintf("installed via package manager (%s); upgrade with %s instead", info.Detail, info.Detail)
	case updater.ReasonPermission:
		return fmt.Sprintf("target directory is not writable (%s); re-run with elevated permissions or replace manually", info.Detail)
	case updater.ReasonDevBuild:
		return "running a development build; pass --force to replace with the latest official release"
	case updater.ReasonUnsupportedArch:
		return fmt.Sprintf("no prebuilt CLI binary is published for %s", info.Detail)
	default:
		return fmt.Sprintf("in-place upgrade is not supported (%s)", info.Reason)
	}
}

func renderCLIProgress(w io.Writer, p updater.ProgressUpdate) {
	const barWidth = 24
	filled := p.Percent * barWidth / 100
	if filled > barWidth {
		filled = barWidth
	}
	if filled < 0 {
		filled = 0
	}
	bar := strings.Repeat("#", filled) + strings.Repeat("-", barWidth-filled)
	if p.BytesTotal > 0 {
		fmt.Fprintf(w, "\r[%s] %3d%%  %s / %s  (%s/s)   ",
			bar, p.Percent,
			formatHumanBytes(p.BytesDownloaded),
			formatHumanBytes(p.BytesTotal),
			formatHumanBytes(p.SpeedBytesPerSec),
		)
	} else {
		fmt.Fprintf(w, "\r[%s] %s downloaded (%s/s)   ",
			bar,
			formatHumanBytes(p.BytesDownloaded),
			formatHumanBytes(p.SpeedBytesPerSec),
		)
	}
}

func formatHumanBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
