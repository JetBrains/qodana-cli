/*
 * Copyright 2021-2024 JetBrains s.r.o.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * https://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/JetBrains/qodana-cli/internal/core/corescan"
	"github.com/JetBrains/qodana-cli/internal/foundation/fs"
	"github.com/JetBrains/qodana-cli/internal/platform"
	platformcmd "github.com/JetBrains/qodana-cli/internal/platform/cmd"
	"github.com/JetBrains/qodana-cli/internal/platform/commoncontext"
	"github.com/JetBrains/qodana-cli/internal/platform/git"
	"github.com/JetBrains/qodana-cli/internal/platform/msg"
	"github.com/JetBrains/qodana-cli/internal/platform/nuget"
	"github.com/JetBrains/qodana-cli/internal/platform/qdenv"
	"github.com/JetBrains/qodana-cli/internal/platform/telemetry"
	"github.com/JetBrains/qodana-cli/internal/platform/utils"
	cienvironment "github.com/cucumber/ci-environment/go"
	"github.com/moby/moby/client"
	"github.com/pterm/pterm"
	log "github.com/sirupsen/logrus"
)

var (
	// DisableCheckUpdates flag to disable checking for updates
	DisableCheckUpdates = false

	releaseUrl = "https://api.github.com/repos/JetBrains/qodana-cli/releases/latest"
)

// CheckForUpdates check GitHub https://github.com/JetBrains/qodana-cli/ for the latest version of CLI release.
func CheckForUpdates(currentVersion string) {
	if currentVersion == "dev" || strings.HasSuffix(
		currentVersion,
		"nightly",
	) || qdenv.IsContainer() || cienvironment.DetectCIEnvironment() != nil || DisableCheckUpdates {
		return
	}
	latestVersion := getLatestVersion()
	if latestVersion != "" && latestVersion != currentVersion {
		msg.WarningMessage(
			"New version of %s CLI is available: %s. See https://jb.gg/qodana-cli/update\n",
			msg.PrimaryBold("qodana"),
			latestVersion,
		)
		DisableCheckUpdates = true
	}
}

// getLatestVersion returns the latest published version of the CLI.
func getLatestVersion() string {
	resp, err := http.Get(releaseUrl)
	if err != nil {
		return ""
	}
	defer func(Body io.ReadCloser) {
		err := Body.Close()
		if err != nil {
			return
		}
	}(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return ""
	}
	bodyText, err := io.ReadAll(resp.Body)
	if err != nil {
		return ""
	}
	result := make(map[string]any)
	err = json.Unmarshal(bodyText, &result)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(result["tag_name"].(string), "v")
}

// OpenDir opens directory in the default file manager
func OpenDir(path string) error {
	var cmd string
	var args []string

	switch runtime.GOOS {
	case "windows":
		cmd = "explorer"
	case "darwin":
		cmd = "open"
	default: // "linux", "freebsd", "openbsd", "netbsd"
		cmd = "xdg-open"
	}
	args = append(args, path)
	return exec.Command(cmd, args...).Start()
}

// IsHomeDirectory returns true if the given path is the user's home directory.
func IsHomeDirectory(path string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	return fs.SameFile(path, home)
}

// isRepository tells whether dir is in a git repository: a diff without its commits tells why.
func isRepository(dir string, logDir string) bool {
	_, err := git.Root(dir, logDir)
	return err == nil
}

// RunAnalysis runs the linter with the given options.
func RunAnalysis(ctx context.Context, c corescan.Context) int {
	log.Debug("Running analysis with options")
	platform.LogContext(&c)

	// the commits are checked by CheckDiffRun
	startHash, err := c.StartHash()
	if err != nil {
		log.Fatal(err)
	}
	scenario := c.DetermineRunScenario(startHash != "")

	if err := installPlugins(c); err != nil {
		telemetry.Fail(telemetry.ReasonPluginsFailed)
		log.Fatalf("Failed to install plugins: %v", err)
	}
	// this way of running needs to do bootstrap twice on different commits and will do it internally
	if !corescan.IsScopedScenario(scenario) && !c.Analyser().IsContainer() {
		utils.Bootstrap(c.QodanaYamlConfig().Bootstrap, c.ProjectDir())
	}
	switch scenario {
	case corescan.RunScenarioFullHistory:
		return runWithFullHistory(ctx, c, startHash)
	case corescan.RunScenarioScoped:
		analyzer := NewScopedAnalyzer(ctx, c, startHash, c.DiffEnd(), defaultRunner)
		return analyzer.RunAnalysis()
	case corescan.RunScenarioReversedScoped:
		analyzer := NewReverseScopedAnalyzer(ctx, c, startHash, c.DiffEnd(), defaultRunner)
		return analyzer.RunAnalysis()
	case corescan.RunScenarioDefault:
		return runQodana(ctx, c)
	default:
		log.Fatalf("Unknown run scenario %s", scenario)
		panic("Unreachable")
	}
}

// CheckDiffRun fails a diff or full-history run whose commits aren't in the repository, instead of running a full analysis.
func CheckDiffRun(commonCtx commoncontext.Context, o platformcmd.CliOptions) error {
	commit := corescan.NormalizeCommit(o.Commit)
	if !o.FullHistory && commit == "" && o.DiffStart == "" && o.DiffEnd == "" {
		return nil
	}
	if !utils.IsInstalled("git") {
		telemetry.GitDiffFailed(telemetry.GitNotInstalled)
		return errors.New("cannot use git related functionality without a git executable")
	}
	start, err := corescan.StartHash(commit, o.DiffStart)
	if err != nil {
		telemetry.Fail(telemetry.ReasonInvalidOptions)
		return err
	}
	if start == "" {
		telemetry.Fail(telemetry.ReasonInvalidOptions)
		if o.FullHistory {
			return errors.New("--full-history needs --commit to start from; to go through the whole history, " +
				"fetch it in full (no shallow clone) and pass its first commit: " +
				"--commit $(git rev-list --max-parents=0 --max-count=1 HEAD)")
		}
		return errors.New("--diff-end needs --diff-start or --commit")
	}
	// the host checks the commits also for a container, which mounts the same repository
	refs := []string{start}
	if !o.FullHistory {
		refs = append(refs, o.DiffEnd) // an empty --diff-end is the current commit
	}
	for i, ref := range refs {
		if ref != "" && !git.RevisionExists(commonCtx.RepositoryRoot, ref, commonCtx.LogDir()) {
			switch {
			case !isRepository(commonCtx.RepositoryRoot, commonCtx.LogDir()):
				telemetry.GitDiffFailed(telemetry.GitNotRepository)
			case i == 0:
				telemetry.GitDiffFailed(telemetry.GitStartCommitMissing)
			default:
				telemetry.GitDiffFailed(telemetry.GitEndCommitMissing)
			}
			return errors.New(missingCommitMessage(ref))
		}
	}
	telemetry.GitDiffSucceeded()
	return nil
}

// missingCommitMessage says that a commit isn't in the repository and how to fetch it.
func missingCommitMessage(hash string) string {
	message := fmt.Sprintf(
		"Commit %s isn't in the repository. "+
			"Fetch the full git history before running Qodana: for example, set fetch-depth: 0 in actions/checkout on GitHub Actions, "+
			"GIT_DEPTH: 0 on GitLab CI, or run git fetch --unshallow. "+
			"If you specified --repository-root, check that it points to the git repository of the project.",
		hash,
	)
	if qdenv.IsContainer() {
		// with a CLI on the host, which has checked the commit, git here may not see the repository
		message += " If the host has the full history, check that git in the container can access the repository: " +
			"a git worktree, for example, points to a path the container doesn't mount."
	}
	return message
}

func runWithFullHistory(ctx context.Context, c corescan.Context, startHash string) int {
	remoteUrl, err := git.RemoteUrl(c.RepositoryRoot(), c.LogDir())
	if err != nil {
		log.Fatal(err)
	}
	branch, err := git.Branch(c.RepositoryRoot(), c.LogDir())
	if err != nil {
		log.Fatal(err)
	}
	if remoteUrl == "" && branch == "" {
		log.Fatal("Please check that project is located within the Git repo. If you specified --repository-root option, check that it points to the right directory.")
	}

	err = git.Clean(c.RepositoryRoot(), c.LogDir())
	if err != nil {
		log.Fatal(err)
	}
	revisions := git.Revisions(c.RepositoryRoot())
	allCommits := len(revisions)
	counter := 0
	var exitCode int

	if startHash != "" {
		for i, revision := range revisions {
			counter++
			if revision == startHash {
				revisions = revisions[i:]
				break
			}
		}
	}

	for _, revision := range revisions {
		counter++

		msg.WarningMessage("[%d/%d] Running analysis for revision %s", counter+1, allCommits, revision)
		err = git.CheckoutAndUpdateSubmodule(c.RepositoryRoot(), revision, true, c.LogDir())
		if err != nil {
			log.Fatal(err)
		}
		msg.EmptyMessage()

		contextForAnalysis := c.WithVcsEnvForFullHistoryAnalysisIteration(remoteUrl, branch, revision)
		exitCode = runQodana(ctx, contextForAnalysis)
	}
	err = git.CheckoutAndUpdateSubmodule(c.RepositoryRoot(), branch, true, c.LogDir())
	if err != nil {
		log.Fatal(err)
	}
	return exitCode
}

func runQodana(ctx context.Context, c corescan.Context) int {
	var exitCode int
	var err error
	if c.Analyser().IsContainer() {
		exitCode = runQodanaContainer(ctx, c)
	} else {
		nuget.UnsetNugetVariables() // TODO: get rid of it from 241 release
		exitCode, err = runQodanaLocal(c)
		if err != nil {
			log.Fatal(err)
		}
	}
	return exitCode
}

// followLinter follows the linter logs and prints the progress.
func followLinter(dockerClient client.APIClient, containerName string, progress *pterm.SpinnerPrinter, scanStages []string) {
	reader, err := dockerClient.ContainerLogs(context.Background(), containerName, containerLogsOptions)
	if err != nil {
		log.Fatal(err.Error())
	}
	defer func(reader io.ReadCloser) {
		err := reader.Close()
		if err != nil {
			log.Fatal(err.Error())
		}
	}(reader)
	scanner := bufio.NewScanner(reader)
	interactive := msg.IsInteractive()
	for scanner.Scan() {
		line := scanner.Text()
		if !interactive && len(line) >= dockerSpecialCharsLength {
			line = line[dockerSpecialCharsLength:]
		}

		line = strings.TrimSuffix(line, "\n")
		if err == nil || len(line) > 0 {
			if strings.Contains(line, "Starting up") {
				msg.UpdateText(progress, scanStages[2])
			}
			if strings.Contains(line, "The Project opening stage completed in") {
				msg.UpdateText(progress, scanStages[3])
			}
			if strings.Contains(line, "The Project configuration stage completed in") {
				msg.UpdateText(progress, scanStages[4])
			}
			if strings.Contains(line, "Detailed summary") {
				msg.UpdateText(progress, scanStages[5])
				if !msg.IsInteractive() {
					msg.EmptyMessage()
				}
			}
			msg.PrintLinterLog(line)
		}
		if err != nil {
			if err != io.EOF {
				log.Errorf("Error scanning docker log stream: %s", err)
			}
			return
		}
	}
}

func getScanStages() []string {
	scanStages := []string{
		"Preparing Qodana Docker images",
		"Starting the analysis engine",
		"Opening the project",
		"Configuring the project",
		"Analyzing the project",
		"Preparing the report",
	}
	for i, stage := range scanStages {
		scanStages[i] = msg.PrimaryBold("[%d/%d] ", i+1, len(scanStages)+1) + msg.Primary(stage)
	}
	return scanStages
}
