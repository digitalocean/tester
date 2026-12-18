package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/digitalocean/tester/runner"
	"github.com/digitalocean/tester/telemetry"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var runCmd = &cobra.Command{
	Use:   "run",
	Short: "start a test runner",
	Args:  cobra.ExactArgs(0),
	Run: func(cmd *cobra.Command, args []string) {
		telemetryShutdown, err := telemetry.Setup(context.Background(), "tester-runner")
		if err != nil {
			log.Fatalf("failed to configure telemetry: %s", err)
		}
		defer func() {
			if err := telemetryShutdown(context.Background()); err != nil {
				log.Printf("failed to flush telemetry: %s", err)
			}
		}()

		opts := []runner.Option{runner.WithTesterAddr(viper.GetString("run-tester-addr"))}
		if apiKey := viper.GetString("run-api-key"); apiKey != "" {
			opts = append(opts, runner.WithAPIKey(apiKey))
		}
		if testBinsPath := viper.GetString("run-test-bins-path"); testBinsPath != "" {
			opts = append(opts, runner.WithTestBinsPath(testBinsPath))
		}
		if localTestBinsOnly := viper.GetBool("run-local-test-bins-only"); localTestBinsOnly {
			opts = append(opts, runner.WithLocalTestBinsOnly())
		}
		if packageWhitelist := viper.GetStringSlice("run-packages-include"); len(packageWhitelist) > 0 {
			opts = append(opts, runner.WithPackageWhitelist(packageWhitelist))
		}
		if packageBlacklist := viper.GetStringSlice("run-packages-exclude"); len(packageBlacklist) > 0 {
			opts = append(opts, runner.WithPackageBlacklist(packageBlacklist))
		}

		concurrency := viper.GetInt("run-concurrency")
		if concurrency < 1 {
			log.Fatalf("--concurrency must be at least 1, got %d", concurrency)
		}
		// With one runner nothing changes. With several that download test
		// binaries, each gets its own subdirectory of the given path, so they
		// do not write the same files at the same time. Runners that only use
		// binaries that are already there share the path.
		testBinsPath := viper.GetString("run-test-bins-path")
		perSlotDirs := concurrency > 1 && testBinsPath != "" && !viper.GetBool("run-local-test-bins-only")
		slots := make([]slot, 0, concurrency)
		for i := 0; i < concurrency; i++ {
			slotOpts := append([]runner.Option(nil), opts...)
			if perSlotDirs {
				dir := filepath.Join(testBinsPath, fmt.Sprintf("slot-%d", i))
				if err := os.MkdirAll(dir, 0o755); err != nil {
					log.Fatalf("failed to create test binary directory %s: %s", dir, err)
				}
				slotOpts = append(slotOpts, runner.WithTestBinsPath(dir))
			}
			r, err := runner.New(slotOpts...)
			if err != nil {
				log.Fatalf("failed to construct runner: %s", err)
			}
			slots = append(slots, r)
		}

		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			defer close(c)
			<-c
			log.Println("shutting down")

			{
				// Give one minute for running requests to complete
				ctx, cancel := context.WithTimeout(context.Background(), 1*time.Minute)
				defer cancel()

				log.Printf("attempting to stop runner...")
				stopAll(ctx, slots)
			}
		}()

		log.Printf("starting test runner (%d at a time)", concurrency)
		runAll(slots)
		log.Printf("ending test runner")
	},
}

func init() {
	runCmd.Flags().String("tester-addr", "http://0.0.0.0:8080", "The address where the tester server is listening on")
	viper.BindPFlag("run-tester-addr", runCmd.Flags().Lookup("tester-addr"))

	runCmd.Flags().String("api-key", "", "Symmetric key for API Auth")
	viper.BindPFlag("run-api-key", runCmd.Flags().Lookup("api-key"))

	runCmd.Flags().String("test-bins-path", "", "Path to look for and store test binaries")
	viper.BindPFlag("run-test-bins-path", runCmd.Flags().Lookup("test-bins-path"))

	runCmd.Flags().Bool("local-test-bins-only", false, "Disables downloading remote test binaries")
	viper.BindPFlag("run-local-test-bins-only", runCmd.Flags().Lookup("local-test-bins-only"))

	runCmd.Flags().Int("concurrency", 1, "How many runs this process works on at the same time")
	viper.BindPFlag("run-concurrency", runCmd.Flags().Lookup("concurrency"))

	runCmd.Flags().StringSlice("packages-include", nil, "Whitelist of packages to include for claiming")
	viper.BindPFlag("run-packages-include", runCmd.Flags().Lookup("packages-include"))

	runCmd.Flags().StringSlice("packages-exclude", nil, "Blacklist of packages to exclude for claiming")
	viper.BindPFlag("run-packages-exclude", runCmd.Flags().Lookup("packages-exclude"))
}
