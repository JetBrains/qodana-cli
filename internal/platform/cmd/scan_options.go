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

package platformcmd

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/JetBrains/qodana-cli/internal/platform/product"
	"github.com/JetBrains/qodana-cli/internal/platform/qdenv"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

type CliOptions struct {
	ResultsDir                string
	CacheDir                  string
	ProjectDir                string
	RepositoryRoot            string
	ReportDir                 string
	CoverageDir               string
	Linter                    string
	Image                     string
	WithinDocker              string
	Ide                       string
	OnlyDirectory             string
	DisableSanity             bool
	ProfileName               string
	ProfilePath               string
	RunPromo                  string
	Baseline                  string
	BaselineIncludeAbsent     bool
	SaveReport                bool
	ShowReport                bool
	ShowReportPort            int
	Port                      int //DEPRECATED
	Property                  []string
	Script                    string
	FailThreshold             string
	ReportCoverageProblems    string
	Commit                    string
	DiffStart                 string
	DiffEnd                   string
	ReversePrAnalysis         bool
	AnalysisId                string
	Env_                      []string
	Volumes                   []string
	User                      string
	PrintProblems             bool
	GenerateCodeClimateReport bool
	SendBitBucketInsights     bool
	SkipPull                  bool
	ClearCache                bool
	ConfigName                string
	FullHistory               bool
	ApplyFixes                bool
	Cleanup                   bool
	FixesStrategy             string // note: deprecated option
	NoStatistics              bool
	AirGapped                 bool
	CdnetSolution             string // cdnet specific options
	CdnetProject              string
	CdnetConfiguration        string
	CdnetPlatform             string
	CdnetNoBuild              bool
	ClangCompileCommands      string // clang specific options
	ClangArgs                 string
	AnalysisTimeoutMs         int
	AnalysisTimeoutExitCode   int
	JvmDebugPort              int
	GlobalConfigurationsDir   string
	GlobalConfigurationId     string
}

func (o CliOptions) Env() []string {
	env := make([]string, len(o.Env_))
	copy(env, o.Env_)
	return env
}

// NoCliStatistics reports whether the CLI sends no statistics of its own.
func (o CliOptions) NoCliStatistics() bool {
	return o.NoStatistics || o.AirGapped
}

func ComputeFlags(cmd *cobra.Command, options *CliOptions) error {
	flags := cmd.Flags()
	flags.SortFlags = false

	if !qdenv.IsContainer() {
		flags.StringVarP(
			&options.Linter,
			"linter",
			"l",
			"",
			"Defines the linter to be used for analysis. Default value is determined based on project files.\nAvailable values: "+strings.Join(
				product.AllNames,
				", ",
			)+".\n!Legacy note!: Until version 2025.2 this parameter was used to define a docker image. This behavior is deprecated but supported for backward compatibility. Please use parameters --linter and --within-docker=true or --image instead.",
		)

		flags.StringVar(
			&options.WithinDocker,
			"within-docker",
			"",
			"Defines if analysis is performed within a docker container or not.\nSet to 'false' for performing analysis in native mode. Set to 'true' for performing analysis within a docker container.\nThe image for container creation will be chosen automatically based on the value of the --linter param (e.g. jetbrains/qodana-jvm for --linter=qodana-jvm).\nDefault value is defined dynamically depending on the current environment and project.",
		)

		flags.StringVar(
			&options.Image,
			"image",
			"",
			"Defines an image to be used for analysis execution.\nSets --within-docker=true. Sets --linter to the one preinstalled within the image.\nAvailable images are: "+
				product.JvmLinter.Image()+", "+product.DotNetLinter.Image()+", etc. Full list of images is available at https://hub.docker.com/u/jetbrains?search=qodana .",
		)
	}
	flags.StringVar(
		&options.Ide,
		"ide",
		os.Getenv(qdenv.QodanaDistEnv),
		fmt.Sprintf(
			"Use to run Qodana without a container. Not compatible with --linter option. Available codes are %s, add -EAP part to obtain EAP versions",
			strings.Join(product.AllNativeProductCodes, ", "),
		),
	)

	flags.StringVarP(&options.ProjectDir, "project-dir", "i", ".", "Root directory of the inspected project")
	flags.StringVar(
		&options.RepositoryRoot,
		"repository-root",
		"",
		"Path to the root of the Git repository. This directory must be the same as --project-dir or contain the project directory inside it.",
	)
	flags.StringVarP(
		&options.ResultsDir,
		"results-dir",
		"o",
		"",
		"Override directory to save Qodana inspection results to (default <userCacheDir>/JetBrains/<linter>/results)",
	)
	flags.StringVar(
		&options.CacheDir,
		"cache-dir",
		"",
		"Override cache directory (default <userCacheDir>/JetBrains/<linter>/cache)",
	)
	flags.StringVarP(
		&options.ReportDir,
		"report-dir",
		"r",
		"",
		"Override directory to save Qodana HTML report to (default <userCacheDir>/JetBrains/<linter>/results/report)",
	)

	flags.BoolVar(
		&options.PrintProblems,
		"print-problems",
		false,
		"Print all found problems by Qodana in the CLI output",
	)
	flags.BoolVar(
		&options.GenerateCodeClimateReport,
		"code-climate",
		qdenv.IsGitLab(),
		"Generate a Code Climate report in SARIF format (compatible with GitLab code Quality), will be saved to the results directory (default true if Qodana is executed on GitLab CI)",
	)
	flags.BoolVar(
		&options.SendBitBucketInsights,
		"bitbucket-insights",
		qdenv.IsBitBucket(),
		"Send the results BitBucket Code Insights, no additional configuration required if ran in BitBucket Pipelines (default true if Qodana is executed on BitBucket Pipelines)",
	)
	flags.BoolVar(&options.ClearCache, "clear-cache", false, "Clear the local Qodana cache before running the analysis")
	flags.BoolVarP(&options.ShowReport, "show-report", "w", false, "Serve HTML report on port")
	flags.IntVar(
		&options.Port,
		"port",
		0,
		"Port to serve the report on (DEPRECATED, use --show-report-port instead)",
	)
	flags.IntVar(&options.ShowReportPort, "show-report-port", 0, "Port to serve the report on")
	flags.StringVar(
		&options.ConfigName,
		"config",
		"",
		"Set a custom configuration file instead of 'qodana.yaml'. Relative paths in the configuration will be based on the project directory.",
	)

	flags.StringVarP(
		&options.AnalysisId,
		"analysis-id",
		"a",
		uuid.New().String(),
		"Unique report identifier (GUID) to be used by Qodana Cloud",
	)
	flags.StringVarP(
		&options.Baseline,
		"baseline",
		"b",
		"",
		"Provide the path to an existing SARIF report to be used in the baseline state calculation",
	)
	flags.BoolVar(
		&options.BaselineIncludeAbsent,
		"baseline-include-absent",
		false,
		"Include in the output report the results from the baseline run that are absent in the current run",
	)
	flags.BoolVar(
		&options.FullHistory,
		"full-history",
		false,
		"Go through the commit history from --commit and run the analysis on each commit. Needs --commit. Could take a long time.",
	)
	flags.StringVar(
		&options.Commit,
		"commit",
		"",
		"Commit to start a diff run from. Only files changed between this commit and --diff-end will be analysed. If combined with --full-history, the full history analysis starts from this commit. The commit must be in the repository, so fetch the full git history (no shallow clone).",
	)
	flags.StringVar(
		&options.FailThreshold,
		"fail-threshold",
		"",
		"Set the number of problems that will serve as a quality gate. If this number is reached, the inspection run is terminated with a non-zero exit code",
	)
	flags.Func(
		"report-coverage-problems",
		"Report coverage problems. This option overrides coverage.reportProblems in qodana.yaml.",
		func(value string) error {
			parsed, err := strconv.ParseBool(value)
			if err != nil {
				return err
			}
			options.ReportCoverageProblems = strconv.FormatBool(parsed)
			return nil
		},
	)
	flags.BoolVar(
		&options.DisableSanity,
		"disable-sanity",
		false,
		"Skip running the inspections configured by the sanity profile",
	)
	flags.StringVar(
		&options.OnlyDirectory,
		"source-directory",
		"",
		"Deprecated. Use --only-directory instead.",
	)
	flags.StringVarP(
		&options.OnlyDirectory,
		"only-directory",
		"d",
		"",
		"Directory inside the project-dir directory must be inspected. If not specified, the whole project is inspected",
	)
	flags.StringVarP(&options.ProfileName, "profile-name", "n", "", "Profile name defined in the project")
	flags.StringVarP(&options.ProfilePath, "profile-path", "p", "", "Path to the profile file")
	flags.StringVar(
		&options.RunPromo,
		"run-promo",
		"",
		"Set to 'true' to have the application run the inspections configured by the promo profile; set to 'false' otherwise (default: 'true' only if Qodana is executed with the default profile)",
	)
	flags.StringVar(&options.Script, "script", "default", "Override the run scenario")
	flags.StringVar(&options.CoverageDir, "coverage-dir", "", "Directory with coverage data to process")

	flags.BoolVar(&options.ApplyFixes, "apply-fixes", false, "Apply all available quick-fixes, including cleanup")
	flags.BoolVar(&options.Cleanup, "cleanup", false, "Run project cleanup")
	flags.StringVar(
		&options.FixesStrategy,
		"fixes-strategy",
		"",
		"Set the strategy for applying quick-fixes. Available values: 'apply', 'cleanup', 'none'",
	)

	flags.StringArrayVar(
		&options.Property,
		"property",
		[]string{},
		"Set a JVM property to be used while running Qodana using the --property property.name=value1,value2,...,valueN notation",
	)
	flags.BoolVarP(&options.SaveReport, "save-report", "s", true, "Generate HTML report")

	flags.IntVar(
		&options.AnalysisTimeoutMs,
		"timeout",
		-1,
		"Qodana analysis time limit in milliseconds. If reached, the analysis is terminated, process exits with code timeout-exit-code. Negative – no timeout",
	)
	flags.IntVar(&options.AnalysisTimeoutExitCode, "timeout-exit-code", 1, "See timeout option")

	flags.StringVar(
		&options.DiffStart,
		"diff-start",
		"",
		"Commit to start a diff run from. Only files changed between --diff-start and --diff-end will be analysed. The commit must be in the repository, so fetch the full git history (no shallow clone).",
	)
	flags.StringVar(
		&options.DiffEnd,
		"diff-end",
		"",
		"Commit to end a diff run on, the current commit by default. Needs --diff-start or --commit. Only files changed between --diff-start and --diff-end will be analysed.",
	)
	flags.BoolVar(
		&options.ReversePrAnalysis,
		"reverse",
		false,
		"Override the default run-scenario for diff runs to always use the reverse-scoped script",
	)

	flags.IntVar(&options.JvmDebugPort, "jvm-debug-port", -1, "Enable JVM remote debug under given port")

	flags.BoolVar(
		&options.NoStatistics,
		"no-statistics",
		false,
		"Disable sending anonymous statistics",
	)
	flags.BoolVar(
		&options.AirGapped,
		"air-gapped",
		false,
		"Run in a network with no access to the internet: the linter does not update the statistics schema and does not upload statistics",
	)
	flags.StringVar(
		&options.ClangCompileCommands,
		"compile-commands",
		"./build/compile_commands.json",
		"[qodana-clang specific] Path to compile_commands.json. Should be relative to the project directory.",
	)
	flags.StringVar(
		&options.ClangArgs, "clang-args", "",
		`[qodana-clang specific] Extra arguments for clang. `+
			`Tokens are split using POSIX shell quoting rules. `+
			`By default appended after '--' as compiler args; include '--' yourself `+
			`to pass clang-tidy options first, e.g. '--config-file=X -- -Wno-foo'.`,
	)
	flags.StringVar(&options.CdnetSolution, "solution", "", "[qodana-cdnet specific] Relative path to solution file")
	flags.StringVar(&options.CdnetProject, "project", "", "[qodana-cdnet specific] Relative path to project file")
	flags.StringVar(&options.CdnetConfiguration, "configuration", "", "[qodana-cdnet specific] Build configuration")
	flags.StringVar(&options.CdnetPlatform, "platform", "", "[qodana-cdnet specific] Build platform")
	flags.BoolVar(
		&options.CdnetNoBuild,
		"no-build",
		false,
		"[qodana-cdnet specific] Do not build the project before analysis",
	)

	if !qdenv.IsContainer() {
		flags.StringArrayVarP(
			&options.Env_,
			"env",
			"e",
			[]string{},
			"Only for container runs. Define additional environment variables for the Qodana container (you can use the flag multiple times). CLI is not reading full host environment variables and does not pass it to the Qodana container for security reasons",
		)
		flags.StringArrayVarP(
			&options.Volumes,
			"volume",
			"v",
			[]string{},
			"Only for container runs. Define additional volumes for the Qodana container (you can use the flag multiple times)",
		)
		flags.StringVarP(
			&options.User,
			"user",
			"u",
			"auto",
			"Only for container runs. Override user inside the Qodana container. "+
				"Format: uid[:gid] (e.g. '0:0' for root, '$(id -u):$(id -g)' for current user). "+
				"Default: current system user, or root in privileged images",
		)
		flags.BoolVar(
			&options.SkipPull,
			"skip-pull",
			false,
			"Only for container runs. Skip pulling the latest Qodana container",
		)
		cmd.MarkFlagsMutuallyExclusive("linter", "ide")
		cmd.MarkFlagsMutuallyExclusive("skip-pull", "ide")
		cmd.MarkFlagsMutuallyExclusive("volume", "ide")
		cmd.MarkFlagsMutuallyExclusive("user", "ide")
		cmd.MarkFlagsMutuallyExclusive("env", "ide")
	}

	globalConfigDirOptionName := "global-config-dir"
	globalConfigIdOptionName := "global-config-id"
	flags.StringVar(
		&options.GlobalConfigurationsDir,
		globalConfigDirOptionName,
		"",
		fmt.Sprintf(
			"Path to the global configurations directory with `qodana-global-configurations.yaml` file in the root, must be specified with '--%s'",
			globalConfigIdOptionName,
		),
	)
	flags.StringVar(
		&options.GlobalConfigurationId,
		globalConfigIdOptionName,
		"",
		fmt.Sprintf(
			"Id of the global configuration defined in qodana-global-configurations.yaml, must be specified with '--%s'",
			globalConfigDirOptionName,
		),
	)
	err := flags.MarkHidden(globalConfigDirOptionName)
	cmd.MarkFlagsRequiredTogether(globalConfigDirOptionName, globalConfigIdOptionName)
	if err != nil {
		return err
	}
	err = flags.MarkHidden(globalConfigIdOptionName)
	if err != nil {
		return err
	}

	cmd.MarkFlagsMutuallyExclusive("script", "full-history")
	cmd.MarkFlagsMutuallyExclusive("commit", "script", "diff-start")
	cmd.MarkFlagsMutuallyExclusive("profile-name", "profile-path")
	cmd.MarkFlagsMutuallyExclusive("apply-fixes", "cleanup")
	cmd.MarkFlagsMutuallyExclusive("source-directory", "only-directory")

	if err = cmd.Flags().MarkDeprecated("fixes-strategy", "use --apply-fixes / --cleanup instead"); err != nil {
		return err
	}
	if err = cmd.Flags().MarkDeprecated(
		"ide",
		"use --linter with corresponding linter type and --within-docker=false instead",
	); err != nil {
		return err
	}
	if err = cmd.Flags().MarkDeprecated(
		"source-directory",
		"--source-directory is deprecated, use --only-directory instead",
	); err != nil {
		return err
	}
	if err = cmd.Flags().MarkHidden("jvm-debug-port"); err != nil {
		return err
	}
	return nil
}

// GetShowReportPort returns --show-report-port or --port or default as a fallback for backwards compatibility
func (o CliOptions) GetShowReportPort() int {
	if o.ShowReportPort != 0 {
		return o.ShowReportPort
	}
	if o.Port != 0 {
		log.Warn("Flag --port is deprecated, use --show-report-port instead")
		return o.Port
	}
	return 8080
}
