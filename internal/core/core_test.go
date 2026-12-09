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
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/JetBrains/qodana-cli/internal/cloud"
	"github.com/JetBrains/qodana-cli/internal/core/corescan"
	"github.com/JetBrains/qodana-cli/internal/core/startup"
	"github.com/JetBrains/qodana-cli/internal/platform"
	platformcmd "github.com/JetBrains/qodana-cli/internal/platform/cmd"
	"github.com/JetBrains/qodana-cli/internal/platform/commoncontext"
	"github.com/JetBrains/qodana-cli/internal/platform/product"
	"github.com/JetBrains/qodana-cli/internal/platform/qdcontainer"
	"github.com/JetBrains/qodana-cli/internal/platform/qdenv"
	"github.com/JetBrains/qodana-cli/internal/platform/qdyaml"
	"github.com/JetBrains/qodana-cli/internal/platform/tokenloader"
	"github.com/JetBrains/qodana-cli/internal/platform/utils"
	log "github.com/sirupsen/logrus"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDockerCliArgs(t *testing.T) {
	dir, _ := os.Getwd()
	projectDir := filepath.Join(dir, "project")
	cacheDir := filepath.Join(dir, "cache")
	resultsDir := filepath.Join(dir, "results")

	err := os.Unsetenv(qdenv.QodanaDockerEnv)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		majorVersion string
		cb           corescan.ContextBuilder
		res          []string
	}{
		{
			name:         "typical set up",
			majorVersion: "2024.2",
			cb: corescan.ContextBuilder{
				ProjectDir:             projectDir,
				RepositoryRoot:         projectDir,
				CacheDir:               cacheDir,
				ResultsDir:             resultsDir,
				Analyser:               product.JvmLinter.DockerAnalyzer(),
				OnlyDirectory:          "./src",
				DisableSanity:          true,
				RunPromo:               "true",
				ReportCoverageProblems: "true",
				Baseline:               "qodana.sarif.json",
				BaselineIncludeAbsent:  true,
				SaveReport:             true,
				ShowReport:             true,
				ShowReportPort:         8888,
				Property:               []string{"foo.baz=bar", "foo.bar=baz"},
				Script:                 "default",
				FailThreshold:          "0",
				AnalysisId:             "id",
				Env:                    []string{"A=B"},
				Volumes:                []string{"/tmp/foo:/tmp/foo"},
				User:                   "1001:1001",
				PrintProblems:          true,
				ProfileName:            "Default",
				ApplyFixes:             true,
			},
			res: []string{
				"--save-report",
				"--only-directory",
				"./src",
				"--disable-sanity",
				"--profile-name",
				"Default",
				"--run-promo",
				"true",
				"--baseline",
				"qodana.sarif.json",
				"--baseline-include-absent",
				"--fail-threshold",
				"0",
				"--report-coverage-problems",
				"true",
				"--fixes-strategy",
				"apply",
				"--analysis-id",
				"id",
				"--property=foo.baz=bar",
				"--property=foo.bar=baz",
			},
		},
		{
			name:         "deprecated --fixes-strategy=apply",
			majorVersion: "2024.2",
			cb: corescan.ContextBuilder{
				ProjectDir:     projectDir,
				RepositoryRoot: projectDir,
				CacheDir:       cacheDir,
				ResultsDir:     resultsDir,
				FixesStrategy:  "apply",
				Analyser:       product.JvmLinter.DockerAnalyzer(),
			},
			res: []string{
				"--fixes-strategy",
				"apply",
			},
		},
		{
			name:         "deprecated --fixes-strategy=cleanup",
			majorVersion: "2024.3",
			cb: corescan.ContextBuilder{
				ProjectDir:     projectDir,
				RepositoryRoot: projectDir,
				CacheDir:       cacheDir,
				ResultsDir:     resultsDir,
				FixesStrategy:  "cleanup",
				Analyser:       product.JvmLinter.DockerAnalyzer(),
			},
			res: []string{
				"--fixes-strategy",
				"cleanup",
			},
		},
		{
			name:         "ProjectDir subdirectory of RepositoryRoot in container",
			majorVersion: "2025.3",
			cb: corescan.ContextBuilder{
				ProjectDir:     filepath.Join(projectDir, "subproject"),
				RepositoryRoot: projectDir,
				CacheDir:       cacheDir,
				ResultsDir:     resultsDir,
				Analyser:       product.JvmLinter.DockerAnalyzer(),
			},
			res: []string{
				"--project-dir",
				qdcontainer.MountDir + "/subproject",
				"--repository-root",
				qdcontainer.MountDir,
			},
		},
	} {
		t.Run(
			tc.name, func(t *testing.T) {
				tc.cb.Prod.Version = tc.majorVersion
				context := tc.cb.Build()
				args := GetIdeArgs(context)
				assert.Equal(t, tc.res, args)
			},
		)
	}
}

func TestTeamCityLicenseAuditCompatibilityArgs(t *testing.T) {
	logger := log.StandardLogger()
	originalOutput := logger.Out
	t.Cleanup(func() { logger.SetOutput(originalOutput) })

	for _, tc := range []struct {
		name        string
		environment string
		properties  []string
		want        []string
		wantWarning bool
	}{
		{
			name:        "old TeamCity user property overrides compatibility property",
			environment: "teamcity:2026.0:123456",
			properties:  []string{"qodana.license.audit.v2=false"},
			want: []string{
				"--property=qodana.license.audit.v2=true",
				"--property=qodana.license.audit.v2=false",
			},
		},
		{
			name:        "older major version",
			environment: "teamcity:2025.2.1:123456",
			want:        []string{"--property=qodana.license.audit.v2=true"},
		},
		{
			name:        "TeamCity 2026.1 needs the legacy format",
			environment: "teamcity:2026.1:123456",
			want:        []string{"--property=qodana.license.audit.v2=true"},
		},
		{
			name:        "TeamCity 2026.1 EAP needs the legacy format",
			environment: "teamcity:2026.1_EAP:123456",
			want:        []string{"--property=qodana.license.audit.v2=true"},
		},
		{
			name:        "minimum supported version",
			environment: "teamcity:2026.1.2:123456",
			want:        []string{},
		},
		{
			name:        "newer version",
			environment: "teamcity:2026.2:123456",
			want:        []string{},
		},
		{
			name:        "unrelated environment",
			environment: "github-actions:2026.0:123456",
			want:        []string{},
		},
		{
			name:        "bare TeamCity environment",
			environment: "teamcity",
			want:        []string{},
		},
		{
			name:        "malformed version",
			environment: "teamcity:2026.x:123456",
			want:        []string{},
			wantWarning: true,
		},
		{
			name:        "overflowing version",
			environment: "teamcity:999999999999999999999999.1:123456",
			want:        []string{},
			wantWarning: true,
		},
	} {
		t.Run(
			tc.name, func(t *testing.T) {
				var output bytes.Buffer
				logger.SetOutput(&output)

				args := GetIdeArgs(
					corescan.ContextBuilder{
						Analyser: product.JvmLinter.DockerAnalyzer(),
						Env:      []string{qdenv.QodanaEnv + "=" + tc.environment},
						Property: tc.properties,
					}.Build(),
				)

				assert.Equal(t, tc.want, args)
				if tc.wantWarning {
					assert.Contains(t, output.String(), "Cannot parse TeamCity version")
				} else {
					assert.Empty(t, output.String())
				}
			},
		)
	}
}

func TestCliArgs(t *testing.T) {
	dir, _ := os.Getwd()
	projectDir := filepath.Join(dir, "project")
	cacheDir := filepath.Join(dir, "cache")
	resultsDir := filepath.Join(dir, "results")

	home := string(os.PathSeparator) + "opt" + string(os.PathSeparator) + "idea"
	ideScript := filepath.Join(home, "bin", "idea.sh")
	prod := product.Product{
		IdeScript: ideScript,
		Home:      home,
	}
	err := os.Unsetenv(qdenv.QodanaDockerEnv)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		majorVersion string
		cb           corescan.ContextBuilder
		res          []string
	}{
		{
			name:         "typical set up",
			majorVersion: "2025.3",
			cb: corescan.ContextBuilder{
				ProjectDir:                projectDir,
				RepositoryRoot:            projectDir,
				CacheDir:                  cacheDir,
				ResultsDir:                resultsDir,
				EffectiveConfigurationDir: "/qdconfig",
				Analyser:                  product.JvmLinter.NativeAnalyzer(),
				OnlyDirectory:             "./src",
				DisableSanity:             true,
				RunPromo:                  "true",
				ReportCoverageProblems:    "true",
				Baseline:                  "qodana.sarif.json",
				BaselineIncludeAbsent:     true,
				SaveReport:                true,
				ShowReport:                true,
				ShowReportPort:            8888,
				Property:                  []string{"foo.baz=bar", "foo.bar=baz"},
				Script:                    "default",
				FailThreshold:             "0",
				AnalysisId:                "id",
				Env:                       []string{"A=B"},
				Volumes:                   []string{"/tmp/foo:/tmp/foo"},
				User:                      "1001:1001",
				PrintProblems:             true,
				ProfileName:               "Default",
				ApplyFixes:                true,
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"qodana",
				"--only-directory",
				"./src",
				"--disable-sanity",
				"--profile-name",
				"Default",
				"--run-promo",
				"true",
				"--baseline",
				"qodana.sarif.json",
				"--baseline-include-absent",
				"--fail-threshold",
				"0",
				"--report-coverage-problems",
				"true",
				"--apply-fixes",
				"--config-dir",
				"/qdconfig",
				projectDir,
				resultsDir,
			},
		},
		{
			name:         "arguments with spaces, no properties for local runs",
			majorVersion: "2024.1",
			cb: corescan.ContextBuilder{
				ProjectDir:     projectDir,
				RepositoryRoot: projectDir,
				CacheDir:       cacheDir,
				ResultsDir:     resultsDir,
				ProfileName:    "separated words",
				Property:       []string{"qodana.format=SARIF_AND_PROJECT_STRUCTURE", "qodana.variable.format=JSON"},
				Analyser:       product.JvmLinter.NativeAnalyzer(),
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"inspect",
				"qodana",
				"--profile-name",
				"separated words",
				projectDir,
				resultsDir,
			},
		},
		{
			name:         "--fixes-strategy=apply for new versions",
			majorVersion: "2023.3",
			cb: corescan.ContextBuilder{
				ProjectDir:     projectDir,
				RepositoryRoot: projectDir,
				CacheDir:       cacheDir,
				ResultsDir:     resultsDir,
				FixesStrategy:  "apply",
				Analyser:       product.JvmLinter.NativeAnalyzer(),
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"inspect",
				"qodana",
				"--apply-fixes",
				projectDir,
				resultsDir,
			},
		},
		{
			name:         "--fixes-strategy=cleanup for new versions",
			majorVersion: "2023.3",
			cb: corescan.ContextBuilder{
				ProjectDir:     projectDir,
				RepositoryRoot: projectDir,
				CacheDir:       cacheDir,
				ResultsDir:     resultsDir,
				FixesStrategy:  "cleanup",
				Analyser:       product.JvmLinter.NativeAnalyzer(),
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"inspect",
				"qodana",
				"--cleanup",
				projectDir,
				resultsDir,
			},
		},
		{
			name:         "--fixes-strategy=none overrides qodana.yaml for new versions",
			majorVersion: "2023.3",
			cb: corescan.ContextBuilder{
				ProjectDir:     projectDir,
				RepositoryRoot: projectDir,
				CacheDir:       cacheDir,
				ResultsDir:     resultsDir,
				FixesStrategy:  "none",
				Analyser:       product.JvmLinter.NativeAnalyzer(),
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"inspect",
				"qodana",
				"--fixes-strategy",
				"none",
				projectDir,
				resultsDir,
			},
		},
		{
			name:         "--cleanup wins over --fixes-strategy=none",
			majorVersion: "2023.3",
			cb: corescan.ContextBuilder{
				ProjectDir:     projectDir,
				RepositoryRoot: projectDir,
				CacheDir:       cacheDir,
				ResultsDir:     resultsDir,
				Cleanup:        true,
				FixesStrategy:  "none",
				Analyser:       product.JvmLinter.NativeAnalyzer(),
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"inspect",
				"qodana",
				"--cleanup",
				projectDir,
				resultsDir,
			},
		},
		{
			name:         "no --config-dir in <251",
			majorVersion: "2024.3",
			cb: corescan.ContextBuilder{
				ProjectDir:     projectDir,
				RepositoryRoot: projectDir,
				CacheDir:       cacheDir,
				ResultsDir:     resultsDir,
				FixesStrategy:  "cleanup",
				Analyser:       product.JvmLinter.NativeAnalyzer(),
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"qodana",
				"--cleanup",
				projectDir,
				resultsDir,
			},
		},
		{
			name:         "--config-dir in >=251",
			majorVersion: "2025.1",
			cb: corescan.ContextBuilder{
				ProjectDir:                projectDir,
				RepositoryRoot:            projectDir,
				CacheDir:                  cacheDir,
				ResultsDir:                resultsDir,
				FixesStrategy:             "cleanup",
				EffectiveConfigurationDir: "/qdconfig",
				Analyser:                  product.JvmLinter.NativeAnalyzer(),
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"qodana",
				"--cleanup",
				"--config-dir",
				"/qdconfig",
				projectDir,
				resultsDir,
			},
		},
		{
			name:         "ProjectDir subdirectory of RepositoryRoot in native",
			majorVersion: "2025.3",
			cb: corescan.ContextBuilder{
				ProjectDir:                filepath.Join(projectDir, "subproject"),
				RepositoryRoot:            projectDir,
				CacheDir:                  cacheDir,
				ResultsDir:                resultsDir,
				EffectiveConfigurationDir: "/qdconfig",
				Analyser:                  product.JvmLinter.NativeAnalyzer(),
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"qodana",
				"--config-dir",
				"/qdconfig",
				filepath.Join(projectDir, "subproject"),
				resultsDir,
			},
		},
		{
			name:         "paths with spaces are not quoted for exec",
			majorVersion: "2025.3",
			cb: corescan.ContextBuilder{
				ProjectDir:                filepath.FromSlash("/home/user/my project"),
				RepositoryRoot:            filepath.FromSlash("/home/user/my project"),
				CacheDir:                  cacheDir,
				ResultsDir:                filepath.FromSlash("/home/user/my results"),
				EffectiveConfigurationDir: filepath.FromSlash("/home/user/my config"),
				Analyser:                  product.JvmLinter.NativeAnalyzer(),
			},
			res: []string{
				filepath.FromSlash("/opt/idea/bin/idea.sh"),
				"qodana",
				"--config-dir",
				filepath.FromSlash("/home/user/my config"),
				filepath.FromSlash("/home/user/my project"),
				filepath.FromSlash("/home/user/my results"),
			},
		},
	} {
		t.Run(
			tc.name, func(t *testing.T) {
				updatedProduct := prod
				updatedProduct.Version = tc.majorVersion

				tc.cb.Prod = updatedProduct
				context := tc.cb.Build()
				args := getIdeRunCommand(context)
				assert.Equal(t, tc.res, args)
			},
		)
	}
}

func TestCliArgs_IdeScriptWithSpaces(t *testing.T) {
	home := filepath.FromSlash("/opt/My IDE")
	ideScript := filepath.Join(home, "bin", "idea.sh")
	ctx := corescan.ContextBuilder{
		ProjectDir:     filepath.FromSlash("/home/user/project"),
		RepositoryRoot: filepath.FromSlash("/home/user/project"),
		ResultsDir:     filepath.FromSlash("/home/user/results"),
		CacheDir:       filepath.FromSlash("/home/user/cache"),
		Analyser:       product.JvmLinter.NativeAnalyzer(),
		Prod: product.Product{
			IdeScript: ideScript,
			Home:      home,
			Version:   "2025.3",
		},
	}.Build()

	args := getIdeRunCommand(ctx)
	// With exec.Command, each arg is a separate argv element.
	// Paths must NOT be wrapped in quotes — that would embed literal " characters.
	assert.Equal(t, ideScript, args[0], "IDE script path should not be quoted")
	assert.Equal(t, filepath.FromSlash("/home/user/project"), args[len(args)-2], "project dir should not be quoted")
	assert.Equal(t, filepath.FromSlash("/home/user/results"), args[len(args)-1], "results dir should not be quoted")
}

func TestNativeServicePropertiesContainOnlyRuntimeSetup(t *testing.T) {
	t.Setenv(qdenv.QodanaDockerEnv, "true")
	t.Setenv(qdenv.QodanaTreatAsRelease, "true")
	home := t.TempDir()
	customPlugin := filepath.Join(home, "custom-plugins", "qodana-agents")
	if err := os.MkdirAll(customPlugin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "disabled_plugins.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	context := corescan.ContextBuilder{
		Prod: product.Product{
			Home: home, Version: "2025.2",
		},
		CacheDir:  t.TempDir(),
		ConfigDir: t.TempDir(),
		LogDir:    t.TempDir(),
	}.Build()

	properties := strings.Join(GetNativeServiceProperties(context), "\n")
	assert.Contains(t, properties, "-Didea.config.path=")
	assert.Contains(t, properties, "-Didea.plugins.path=")
	assert.Contains(t, properties, "-Dplugin.path="+customPlugin)
	assert.Contains(t, properties, "-Ddisabled.plugins.file.path="+filepath.Join(home, "disabled_plugins.txt"))
	assert.Contains(t, properties, "-Didea.headless.enable.statistics=false")
	assert.NotContains(t, properties, "qodana.automation")
	assert.NotContains(t, properties, "qodana.coverage")
	assert.NotContains(t, properties, "eap.require.license")
}

func TestCliArgs_ProfileNameWithSpaces(t *testing.T) {
	home := filepath.FromSlash("/opt/idea")
	ideScript := filepath.Join(home, "bin", "idea.sh")

	ctx := corescan.ContextBuilder{
		ProjectDir:     filepath.FromSlash("/home/user/project"),
		RepositoryRoot: filepath.FromSlash("/home/user/project"),
		ResultsDir:     filepath.FromSlash("/home/user/results"),
		CacheDir:       filepath.FromSlash("/home/user/cache"),
		ProfileName:    "My Custom Profile",
		Analyser:       product.JvmLinter.NativeAnalyzer(),
		Prod: product.Product{
			IdeScript: ideScript,
			Home:      home,
			Version:   "2025.3",
		},
	}.Build()

	args := getIdeRunCommand(ctx)
	// With exec.Command, each arg is a separate argv element — the OS handles separation.
	// Embedding literal quotes would make the IDE see the profile name as
	// "My Custom Profile" (with quotes) instead of My Custom Profile.
	for i, arg := range args {
		if arg == "--profile-name" {
			assert.Equal(
				t, "My Custom Profile", args[i+1],
				"profile name should not have embedded quotes for exec.Command",
			)
			return
		}
	}
	t.Fatal("--profile-name not found in args")
}

func TestScanFlags_Script(t *testing.T) {
	b := corescan.ContextBuilder{
		Script:   "custom-script:parameters",
		Analyser: product.PhpLinter.NativeAnalyzer(),
	}
	expected := []string{
		"--script",
		"custom-script:parameters",
	}
	actual := GetIdeArgs(b.Build())
	if !reflect.DeepEqual(expected, actual) {
		t.Fatalf("expected \"%s\" got \"%s\"", expected, actual)
	}
}

func TestLegacyFixStrategies(t *testing.T) {
	cases := []struct {
		name     string
		c        corescan.ContextBuilder
		expected []string
	}{
		{
			name: "apply fixes for a container",
			c: corescan.ContextBuilder{
				ApplyFixes: true,
				Analyser:   product.PhpLinter.DockerAnalyzer(),
			},
			expected: []string{
				"--fixes-strategy",
				"apply",
			},
		},
		{
			name: "cleanup for a container",
			c: corescan.ContextBuilder{
				Cleanup:  true,
				Analyser: product.PhpLinter.DockerAnalyzer(),
			},
			expected: []string{
				"--fixes-strategy",
				"cleanup",
			},
		},
		{
			name: "apply fixes for new IDE",
			c: corescan.ContextBuilder{
				ApplyFixes: true,
				Analyser:   product.PhpLinter.NativeAnalyzer(),
			},
			expected: []string{
				"--apply-fixes",
			},
		},
		{
			name: "fixes for unavailable IDE",
			c: corescan.ContextBuilder{
				Cleanup:  true,
				Analyser: product.CppLinter.NativeAnalyzer(),
			},
			expected: []string{},
		},
	}

	for _, tt := range cases {
		t.Run(
			tt.name, func(t *testing.T) {
				c := tt.c
				if c.Analyser.GetLinter() == product.PhpLinter {
					c.Prod.Version = "2023.3"
				} else {
					c.Prod.Version = "2023.2"
				}

				actual := GetIdeArgs(c.Build())
				if !reflect.DeepEqual(tt.expected, actual) {
					t.Fatalf("expected \"%s\" got \"%s\"", tt.expected, actual)
				}
			},
		)
	}
}

func TestWriteConfig(t *testing.T) {
	// Create a temporary directory to use as the path
	dir := os.TempDir()
	dir = filepath.Join(dir, "writeConfig")
	err := os.MkdirAll(dir, 0o755)
	if err != nil {
		t.Fatalf("failed to create temporary directory: %v", err)
	}
	defer func(path string) {
		err := os.RemoveAll(path)
		if err != nil {
			t.Fatal(err)
		}
	}(dir)

	// Create a sample qodana.yaml file to write
	filename := "qodana.yaml"
	path := filepath.Join(dir, filename)
	q := &qdyaml.QodanaYaml{Version: "1.0"}
	if err := q.WriteConfig(path); err != nil {
		t.Fatalf("failed to write qodana.yaml file: %v", err)
	}

	// Read the contents of the file and check that it matches the expected YAML
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read qodana.yaml file: %v", err)
	}
	expected := "version: \"1.0\"\n"
	if string(data) != expected {
		t.Errorf("file contents do not match expected YAML: %q", string(data))
	}
}

func Test_setDeviceID(t *testing.T) {
	err := os.Unsetenv(qdenv.QodanaRemoteUrl)
	if err != nil {
		return
	}

	tc := "Empty"
	t.Setenv("SALT", "")
	t.Setenv("DEVICEID", "")
	tmpDir := filepath.Join(os.TempDir(), "deviceID")
	err = os.MkdirAll(tmpDir, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	err = os.Chdir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		err := os.Chdir(cwd)
		if err != nil {
			t.Fatal(err)
		}
	}()
	actualDeviceIdSalt := platform.GetDeviceIdSalt(tmpDir)
	if _, err := os.Stat(filepath.Join(tmpDir, ".git", "config")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Case: %s: /tmp/entrypoint/.git/config got created, when it should not", tc)
	}
	expectedDeviceIdSalt := []string{
		"200820300000000-0000-0000-0000-000000000000",
		"0229f593f62e84ad29a64cebb6a9b861",
	}

	if !reflect.DeepEqual(actualDeviceIdSalt, expectedDeviceIdSalt) {
		t.Errorf("Case: %s: deviceIdSalt got %v, expected %v", tc, actualDeviceIdSalt, expectedDeviceIdSalt)
	}

	tc = "FromGit"
	_, err = exec.Command("git", "init").Output()
	if err != nil {
		t.Fatal(err)
	}
	_, err = exec.Command("git", "remote", "add", "origin", "ssh://git@git/repo").Output()
	if err != nil {
		t.Fatal(err)
	}

	actualDeviceIdSalt = platform.GetDeviceIdSalt(tmpDir)
	expectedDeviceIdSalt = []string{
		"200820300000000-a294-0dd1-57f5-9f44b322ff64",
		"e5c8900956f0df2f18f827245f47f04a",
	}

	if !reflect.DeepEqual(actualDeviceIdSalt, expectedDeviceIdSalt) {
		t.Errorf("Case: %s: deviceIdSalt got %v, expected %v", tc, actualDeviceIdSalt, expectedDeviceIdSalt)
	}

	tc = "FromQodanaRemoteUrlEnv"
	t.Setenv("QODANA_REMOTE_URL", "ssh://git@git/repo")
	actualDeviceIdSalt = platform.GetDeviceIdSalt(tmpDir)
	expectedDeviceIdSalt = []string{
		"200820300000000-a294-0dd1-57f5-9f44b322ff64",
		"e5c8900956f0df2f18f827245f47f04a",
	}
	if !reflect.DeepEqual(actualDeviceIdSalt, expectedDeviceIdSalt) {
		t.Errorf("Case: %s: deviceIdSalt got %v, expected %v", tc, actualDeviceIdSalt, expectedDeviceIdSalt)
	}

	tc = "FromEnv"
	t.Setenv("SALT", "salt")
	t.Setenv("DEVICEID", "device")
	actualDeviceIdSalt = platform.GetDeviceIdSalt(tmpDir)
	expectedDeviceIdSalt = []string{
		"device",
		"salt",
	}

	if !reflect.DeepEqual(actualDeviceIdSalt, expectedDeviceIdSalt) {
		t.Errorf("Case: %s: deviceIdSalt got %v, expected %v", tc, actualDeviceIdSalt, expectedDeviceIdSalt)
	}

	err = os.RemoveAll(tmpDir)
	if err != nil {
		return
	}
}

func Test_isProcess(t *testing.T) {
	if utils.FindProcess("non-existing_process") {
		t.Fatal("Found non-existing process")
	}
	var cmd *exec.Cmd
	var cmdString string
	//goland:noinspection GoBoolExpressions
	if runtime.GOOS == "windows" {
		cmd = exec.Command("ping", "-n", "5", "127.0.0.1")
		cmdString = "ping -n 5 127.0.0.1"
	} else {
		cmd = exec.Command("ping", "-c", "5", "127.0.0.1")
		cmdString = "ping -c 5 127.0.0.1"
	}
	go func() {
		err := cmd.Run()
		if err != nil {
			t.Errorf("Failed to start test process: %v", err)
			return
		}
	}()
	time.Sleep(time.Second)
	if !utils.IsProcess(cmdString) {
		t.Errorf("Test process was not found by isProcess")
	}
	time.Sleep(time.Second * 6)
	if utils.IsProcess(cmdString) {
		t.Errorf("Test process was found by isProcess after it should have finished")
	}
}

func Test_createUser(t *testing.T) {
	//goland:noinspection GoBoolExpressions
	if runtime.GOOS == "windows" {
		return
	}

	t.Setenv(qdenv.QodanaDockerEnv, "true")
	tc := "User"
	err := os.MkdirAll("/tmp/entrypoint", 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile("/tmp/entrypoint/passwd", []byte("root:x:0:0:root:/root:/bin/bash\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	startup.CreateUser("/tmp/entrypoint/passwd")
	res := fmt.Sprintf("root:x:0:0:root:/root:/bin/bash\nidea:x:%d:%d:idea:/root:/bin/bash", os.Getuid(), os.Getgid())
	if os.Getuid() == 0 {
		res = "root:x:0:0:root:/root:/bin/bash\n"
	}
	got, err := os.ReadFile("/tmp/entrypoint/passwd")
	if err != nil || string(got) != res {
		t.Errorf("Case: %s: Got: %s\n Expected: %v", tc, got, res)
	}

	tc = "UserAgain"
	startup.CreateUser("/tmp/entrypoint/passwd")
	got, err = os.ReadFile("/tmp/entrypoint/passwd")
	if err != nil || string(got) != res {
		t.Errorf("Case: %s: Got: %s\n Expected: %v", tc, got, res)
	}

	err = os.RemoveAll("/tmp/entrypoint")
	if err != nil {
		t.Fatal(err)
	}
}

func Test_syncIdeaCache(t *testing.T) {
	tmpDir := t.TempDir()

	t.Run(
		"NotExist", func(t *testing.T) {
			err := startup.SyncIdeaCache(filepath.Join(tmpDir, "1"), filepath.Join(tmpDir, "2"), true)
			if err == nil {
				t.Errorf("Expected error when source folder does not exist")
			}
			if _, err := os.Stat(filepath.Join(tmpDir, "2")); err == nil {
				t.Errorf("Folder dst created, when it should not")
			}
		},
	)

	t.Run(
		"NoOverwrite", func(t *testing.T) {
			err := os.MkdirAll(filepath.Join(tmpDir, "1", ".idea", "dir1", "dir2"), os.FileMode(0o755))
			if err != nil {
				t.Fatal(err)
			}
			err = os.MkdirAll(filepath.Join(tmpDir, "2", ".idea", "dir1"), os.FileMode(0o755))
			if err != nil {
				t.Fatal(err)
			}
			err = os.WriteFile(filepath.Join(tmpDir, "1", ".idea", "file1"), []byte("test1"), os.FileMode(0o600))
			if err != nil {
				t.Fatal(err)
			}
			err = os.WriteFile(
				filepath.Join(tmpDir, "1", ".idea", "dir1", "file2"),
				[]byte("test2"),
				os.FileMode(0o600),
			)
			if err != nil {
				t.Fatal(err)
			}
			err = os.WriteFile(
				filepath.Join(tmpDir, "2", ".idea", "dir1", "file2"),
				[]byte("test!"),
				os.FileMode(0o600),
			)
			if err != nil {
				t.Fatal(err)
			}

			err = startup.SyncIdeaCache(filepath.Join(tmpDir, "1"), filepath.Join(tmpDir, "2"), false)
			if err != nil {
				t.Fatalf("syncIdeaCache failed: %v", err)
			}

			if _, err := os.Stat(filepath.Join(tmpDir, "1", ".idea", "dir1", "dir2")); errors.Is(err, os.ErrNotExist) {
				t.Errorf("Resulting folder .idea/dir1/dir2 not found")
			}
			got, err := os.ReadFile(filepath.Join(tmpDir, "2", ".idea", "dir1", "file2"))
			if err != nil || string(got) != "test!" {
				t.Errorf("Got: %s\n Expected: test!", string(got))
			}
		},
	)

	t.Run(
		"Overwrite", func(t *testing.T) {
			err := startup.SyncIdeaCache(filepath.Join(tmpDir, "2"), filepath.Join(tmpDir, "1"), true)
			if err != nil {
				t.Fatalf("syncIdeaCache failed: %v", err)
			}

			got, err := os.ReadFile(filepath.Join(tmpDir, "1", ".idea", "dir1", "file2"))
			if err != nil || string(got) != "test!" {
				t.Errorf("Got: %s\n Expected: test!", string(got))
			}
		},
	)

	t.Run(
		"HasSymlinksAndFileExistsInDst", func(t *testing.T) {
			err := os.MkdirAll(filepath.Join(tmpDir, "1", ".idea", "dir1", "dir2"), os.FileMode(0o755))
			if err != nil {
				t.Fatal(err)
			}
			err = os.MkdirAll(filepath.Join(tmpDir, "2", ".idea", "dir1"), os.FileMode(0o755))
			if err != nil {
				t.Fatal(err)
			}
			err = os.WriteFile(filepath.Join(tmpDir, "1", ".idea", "file1"), []byte("test1"), os.FileMode(0o600))
			if err != nil {
				t.Fatal(err)
			}
			err = os.WriteFile(
				filepath.Join(tmpDir, "1", ".idea", "dir1", "file2"),
				[]byte("test2"),
				os.FileMode(0o600),
			)
			if err != nil {
				t.Fatal(err)
			}
			err = os.WriteFile(
				filepath.Join(tmpDir, "2", ".idea", "dir1", "file2"),
				[]byte("test!"),
				os.FileMode(0o600),
			)
			if err != nil {
				t.Fatal(err)
			}

			err = os.Symlink(
				filepath.Join(tmpDir, "1", ".idea", "dir1", "file2"),
				filepath.Join(tmpDir, "1", ".idea", "dir1", "symlink"),
			)
			if err != nil {
				t.Fatal(err)
			}

			err = startup.SyncIdeaCache(filepath.Join(tmpDir, "1"), filepath.Join(tmpDir, "2"), false)
			if err != nil {
				t.Fatalf("syncIdeaCache failed: %v", err)
			}

			if _, err := os.Stat(filepath.Join(tmpDir, "1", ".idea", "dir1", "dir2")); errors.Is(err, os.ErrNotExist) {
				t.Errorf("Resulting folder .idea/dir1/dir2 not found")
			}
			got, err := os.ReadFile(filepath.Join(tmpDir, "2", ".idea", "dir1", "file2"))
			if err != nil || string(got) != "test!" {
				t.Errorf("Got: %s\n Expected: test!", string(got))
			}
		},
	)

	if err := os.RemoveAll(tmpDir); err != nil {
		t.Fatal(err)
	}
}

func Test_Bootstrap(t *testing.T) {
	tmpDir := filepath.Join(os.TempDir(), "bootstrap")
	err := os.MkdirAll(tmpDir, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	projectDir := tmpDir
	utils.Bootstrap("echo bootstrap: touch qodana.yml > qodana.yaml", projectDir)
	config := qdyaml.TestOnlyLoadLocalNotEffectiveQodanaYaml(projectDir, "qodana.yaml")
	utils.Bootstrap(config.Bootstrap, projectDir)
	if _, err := os.Stat(filepath.Join(projectDir, "qodana.yml")); errors.Is(err, os.ErrNotExist) {
		t.Fatalf("No qodana.yml created by the bootstrap command in qodana.yaml")
	}
	err = os.RemoveAll(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
}

func Test_ideaExitCode(t *testing.T) {
	tmpDir := filepath.Join(os.TempDir(), "exitcode")
	err := os.MkdirAll(tmpDir, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		c      int
		sarif  string
		result int
	}{
		{
			name:   "both exit codes are 0",
			c:      0,
			sarif:  "{\"runs\": [{\"invocations\": [{\"exitCode\": 0}]}]}",
			result: 0,
		},
		{
			name:   "idea.sh exited with 1, no SARIF exitCode",
			c:      1,
			sarif:  "{}",
			result: 1,
		},
		{
			name:   "idea.sh exited successfully, SARIF has exitCode 255",
			c:      0,
			sarif:  "{\"runs\": [{\"invocations\": [{\"exitCode\": 255}]}]}",
			result: 255,
		},
		{
			name:   "idea.sh exited with 1, takes precedence over successful SARIF exitCode",
			c:      1,
			sarif:  "{\"runs\": [{\"invocations\": [{\"exitCode\": 0}]}]}",
			result: 1,
		},
		{
			name:   "SARIF exitCode too large, gets normalized to 1",
			c:      0,
			sarif:  "{\"runs\": [{\"invocations\": [{\"exitCode\": 256}]}]}",
			result: 1,
		},
		{
			name:   "no SARIF exitCode found",
			c:      0,
			sarif:  "{\"runs\": [{\"invocations\": [{\"exitCode2\": 2}]}]}",
			result: 0,
		},
	} {
		t.Run(
			tc.name, func(t *testing.T) {
				err = os.WriteFile(filepath.Join(tmpDir, "qodana-short.sarif.json"), []byte(tc.sarif), 0o600)
				if err != nil {
					t.Fatal(err)
				}
				got := getIdeExitCode(tmpDir, tc.c)
				if got != tc.result {
					t.Errorf("Got: %d, Expected: %d", got, tc.result)
				}
			},
		)
	}
	err = os.RemoveAll(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
}

func TestSetupLicense(t *testing.T) {
	t.Cleanup(func() { cloud.OrganizationAllowsErrorReporting = nil })
	prod := product.Product{
		Code:     "QDJVM",
		IsEap:    false,
		Analyzer: product.JvmLinter.NativeAnalyzer(),
	}
	for _, tc := range []struct {
		name            string
		license         string
		expectedKey     string
		expectedHash    string
		expectedOrgHash string
	}{
		{
			name:            "valid license",
			license:         `{"licenseId":"VA5HGQWQH6","licenseKey":"VA5HGQWQH6","expirationDate":"2023-07-31","licensePlan":"EAP_ULTIMATE_PLUS","projectIdHash":"hash","organizationIdHash":"org hash"}`,
			expectedKey:     "VA5HGQWQH6",
			expectedHash:    "hash",
			expectedOrgHash: "org hash",
		},
		{
			name:            "no organizationIdHash",
			license:         `{"licenseId":"VA5HGQWQH6","licenseKey":"VA5HGQWQH6","expirationDate":"2023-07-31","licensePlan":"EAP_ULTIMATE_PLUS","projectIdHash":"hash"}`,
			expectedKey:     "VA5HGQWQH6",
			expectedHash:    "hash",
			expectedOrgHash: "",
		},
	} {
		t.Run(
			tc.name, func(t *testing.T) {
				svr := httptest.NewServer(
					http.HandlerFunc(
						func(w http.ResponseWriter, r *http.Request) {
							_, _ = fmt.Fprint(w, tc.license)
						},
					),
				)
				defer svr.Close()
				startup.SetupLicenseAndProjectHash(prod, &cloud.QdApiEndpoints{LintersApiUrl: svr.URL}, "token")

				licenseKey := os.Getenv(qdenv.QodanaLicense)
				if licenseKey != tc.expectedKey {
					t.Errorf("expected key to be '%s' got '%s'", tc.expectedKey, licenseKey)
				}

				projectIdHash := os.Getenv(qdenv.QodanaProjectIdHash)
				if projectIdHash != tc.expectedHash {
					t.Errorf("expected projectIdHash to be '%s' got '%s'", tc.expectedHash, projectIdHash)
				}

				if tc.expectedOrgHash == "" {
					_, r := os.LookupEnv(qdenv.QodanaOrganisationIdHash)
					if r {
						t.Errorf("'%s' env shoul not be set", qdenv.QodanaOrganisationIdHash)
					}
				} else {
					orgIdHash := os.Getenv(qdenv.QodanaOrganisationIdHash)
					if orgIdHash != tc.expectedOrgHash {
						t.Errorf("expected organizationIdHash to be '%s' got '%s'", tc.expectedOrgHash, orgIdHash)
					}
				}

				err := os.Unsetenv(qdenv.QodanaLicense)
				if err != nil {
					t.Fatal(err)
				}

				err = os.Unsetenv(qdenv.QodanaProjectIdHash)
				if err != nil {
					t.Fatal(err)
				}

				err = os.Unsetenv(qdenv.QodanaOrganisationIdHash)
				if err != nil {
					t.Fatal(err)
				}
			},
		)
	}
}

func TestSetupLicenseToken(t *testing.T) {
	t.Cleanup(func() { cloud.OrganizationAllowsErrorReporting = nil })
	for _, testData := range []struct {
		name       string
		token      string
		loToken    string
		resToken   string
		sendFus    bool
		sendReport bool
	}{
		{
			name:       "no key",
			token:      "",
			loToken:    "",
			resToken:   "",
			sendFus:    true,
			sendReport: false,
		},
		{
			name:       "with token",
			token:      "a",
			loToken:    "",
			resToken:   "a",
			sendFus:    true,
			sendReport: true,
		},
		{
			name:       "with license only token",
			token:      "",
			loToken:    "b",
			resToken:   "b",
			sendFus:    false,
			sendReport: false,
		},
		{
			name:       "both tokens",
			token:      "a",
			loToken:    "b",
			resToken:   "a",
			sendFus:    true,
			sendReport: true,
		},
	} {
		t.Run(
			testData.name, func(t *testing.T) {
				t.Setenv(qdenv.QodanaLicenseOnlyToken, testData.loToken)
				t.Setenv(qdenv.QodanaToken, testData.token)
				cloud.SetupLicenseToken(testData.token)

				if cloud.Token.Token != testData.resToken {
					t.Errorf("expected token to be '%s' got '%s'", testData.resToken, cloud.Token.Token)
				}

				sendFUS := cloud.Token.IsAllowedToSendFUS()
				if sendFUS != testData.sendFus {
					t.Errorf("expected allow FUS to be '%t' got '%t'", testData.sendFus, sendFUS)
				}

				toSendReports := cloud.Token.IsAllowedToSendReports()
				if toSendReports != testData.sendReport {
					t.Errorf("expected allow send report to be '%t' got '%t'", testData.sendReport, toSendReports)
				}
			},
		)
	}
}

func TestQodanaOptions_RequiresToken(t *testing.T) {
	log.SetLevel(log.DebugLevel)
	tests := []struct {
		name     string
		linter   string
		ide      string
		expected bool
	}{
		{
			qdenv.QodanaToken,
			product.PythonLinter.Image(),
			"",
			true,
		},
		{
			qdenv.QodanaLicense,
			product.PythonLinter.Image(),
			"",
			false,
		},
		{
			"QDPYC docker",
			product.PythonCommunityLinter.Image(),
			"",
			false,
		},
		{
			"QDJVMC ide",
			"",
			product.QDJVMC,
			false,
		},
	}

	for _, tt := range tests {
		var token string
		for _, env := range []string{qdenv.QodanaToken, qdenv.QodanaLicenseOnlyToken, qdenv.QodanaLicense} {
			if os.Getenv(env) != "" {
				token = os.Getenv(env)
				err := os.Unsetenv(env)
				if err != nil {
					t.Fatal(err)
				}
			}
		}

		t.Run(
			tt.name, func(t *testing.T) {
				initArgs := commoncontext.Compute(tt.linter, tt.ide, "", "", "", "", "", "", false, "", "", "")

				switch tt.name {
				case qdenv.QodanaToken:
					t.Setenv(qdenv.QodanaToken, "test")
					initArgs.QodanaToken = "test"
				case qdenv.QodanaLicense:
					t.Setenv(qdenv.QodanaLicense, "test")
				}
				result := tokenloader.IsCloudTokenRequired(initArgs)
				assert.Equal(t, tt.expected, result)
			},
		)
		if token != "" {
			t.Setenv(qdenv.QodanaToken, token)
			t.Setenv(qdenv.QodanaLicenseOnlyToken, token)
		}
	}
}

func TestGetPluginIds(t *testing.T) {
	tests := []struct {
		name     string
		plugins  []qdyaml.Plugin
		expected []string
	}{
		{
			name:     "empty plugins",
			plugins:  []qdyaml.Plugin{},
			expected: []string{},
		},
		{
			name: "single plugin",
			plugins: []qdyaml.Plugin{
				{Id: "plugin1"},
			},
			expected: []string{"plugin1"},
		},
		{
			name: "multiple plugins",
			plugins: []qdyaml.Plugin{
				{Id: "plugin1"},
				{Id: "plugin2"},
				{Id: "plugin3"},
			},
			expected: []string{"plugin1", "plugin2", "plugin3"},
		},
	}

	for _, tt := range tests {
		t.Run(
			tt.name, func(t *testing.T) {
				result := getPluginIds(tt.plugins)
				assert.Equal(t, tt.expected, result)
			},
		)
	}
}

func propertiesFixture(enableStats bool, additionalProperties []string) []string {
	return propertiesFixtureWithConfigPath(
		enableStats,
		filepath.Join(os.TempDir(), "entrypoint", "root", "project"),
		additionalProperties,
	)
}

func propertiesFixtureWithConfigPath(enableStats bool, configPath string, additionalProperties []string) []string {
	properties := []string{
		fmt.Sprintf("-Didea.config.path=%s", configPath),
		fmt.Sprintf("-Didea.headless.enable.statistics=%t", enableStats),
		"-Didea.headless.statistics.device.id=FAKE",
		"-Didea.headless.statistics.salt=FAKE",
		"-Dqodana.automation.guid=FAKE",
		fmt.Sprintf("-Dqodana.coverage.input=%s", qdcontainer.DataCoverageDir),
		fmt.Sprintf("-Didea.log.path=%s", filepath.Join(os.TempDir(), "entrypoint", "results", "log")),
		fmt.Sprintf("-Didea.plugins.path=%s", filepath.Join(os.TempDir(), "entrypoint", "cache", "plugins", "233")),
		fmt.Sprintf("-Didea.system.path=%s", filepath.Join(os.TempDir(), "entrypoint", "cache", "idea", "233")),
		fmt.Sprintf("-Xlog:gc*:%s", filepath.Join(os.TempDir(), "entrypoint", "results", "log", "gc.log")),
		"-XX:MaxRAMPercentage=70",
		"-Dtypescript.service.node.defaultMemoryLimit=1024",
	}
	properties = append(properties, additionalProperties...)
	sort.Strings(properties)
	return properties
}

func Test_Properties(t *testing.T) {
	tmpDir := filepath.Join(os.TempDir(), "entrypoint")
	repositoryRoot := filepath.Join(tmpDir, "root")
	relativePath := "project"
	projectDir := filepath.Join(repositoryRoot, relativePath)
	resultsDir := filepath.Join(tmpDir, "results")
	cacheDir := filepath.Join(tmpDir, "cache")

	cloud.OrganizationAllowsErrorReporting = nil
	t.Cleanup(func() { cloud.OrganizationAllowsErrorReporting = nil })
	t.Setenv(qdenv.QodanaConfEnv, projectDir)
	t.Setenv(qdenv.QodanaDockerEnv, "true")
	t.Setenv("DEVICEID", "FAKE")
	t.Setenv("SALT", "FAKE")

	err := os.MkdirAll(projectDir, 0o755)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name              string
		cliProperties     []string
		qodanaYaml        string
		isContainer       bool
		useRepositoryRoot bool
		expected          []string
	}{
		{
			name:              "no overrides, just defaults and .NET project",
			cliProperties:     []string{},
			qodanaYaml:        "dotnet:\n   project: project.csproj",
			isContainer:       false,
			useRepositoryRoot: false,
			expected:          propertiesFixture(true, []string{"-Dqodana.net.project=project.csproj"}),
		},
		{
			name:              "target frameworks set in YAML",
			cliProperties:     []string{},
			qodanaYaml:        "dotnet:\n   frameworks: net5.0;net6.0",
			isContainer:       false,
			useRepositoryRoot: false,
			expected:          propertiesFixture(true, []string{"-Dqodana.net.targetFrameworks=net5.0;net6.0"}),
		},
		{
			name:              "target frameworks set in YAML in container",
			cliProperties:     []string{},
			qodanaYaml:        "dotnet:\n   frameworks: net5.0;net6.0",
			isContainer:       true,
			useRepositoryRoot: false,
			expected:          propertiesFixture(true, []string{"-Dqodana.net.targetFrameworks=net5.0;net6.0"}),
		},
		{
			name:              "target frameworks not set in container",
			cliProperties:     []string{},
			qodanaYaml:        "",
			isContainer:       true,
			useRepositoryRoot: false,
			expected: propertiesFixture(
				true,
				[]string{"-Dqodana.net.targetFrameworks=!net48;!net472;!net471;!net47;!net462;!net461;!net46;!net452;!net451;!net45;!net403;!net40;!net35;!net20;!net11"},
			),
		},
		{
			name:              "add one CLI property and .NET solution settings",
			cliProperties:     []string{"-xa", "idea.some.custom.property=1"},
			qodanaYaml:        "dotnet:\n   solution: solution.sln\n   configuration: Release\n   platform: x64",
			isContainer:       false,
			useRepositoryRoot: false,
			expected: append(
				propertiesFixture(
					true,
					[]string{
						"-Dqodana.net.solution=solution.sln",
						"-Dqodana.net.configuration=Release",
						"-Dqodana.net.platform=x64",
						"-Didea.some.custom.property=1",
					},
				),
				"-xa",
			),
		},
		{
			name:          "override options from CLI, YAML should be ignored",
			cliProperties: []string{"idea.headless.enable.statistics=false"},
			qodanaYaml: "" +
				"version: \"1.0\"\n" +
				"properties:\n" +
				"  idea.headless.enable.statistics: true\n" +
				"  idea.application.info.value: 0\n",
			isContainer:       false,
			useRepositoryRoot: false,
			expected: append(
				[]string{
					"-Didea.application.info.value=0",
				}, propertiesFixture(false, []string{})...,
			),
		},
		{
			name:              "CLI overrides common configuration path",
			cliProperties:     []string{"idea.config.path=.qodana\\config\\idea"},
			qodanaYaml:        "",
			isContainer:       false,
			useRepositoryRoot: false,
			expected: propertiesFixtureWithConfigPath(
				true,
				".qodana\\config\\idea",
				[]string{},
			),
		},
		{
			name:              "different repositoryRoot adds project root property",
			cliProperties:     []string{},
			qodanaYaml:        "",
			isContainer:       false,
			useRepositoryRoot: true,
			expected: propertiesFixture(
				true,
				[]string{fmt.Sprintf("-Dqodana.path.to.project.dir.from.project.root=%s", relativePath)},
			),
		},
	} {
		t.Run(
			tc.name, func(t *testing.T) {
				if tc.isContainer {
					t.Setenv(qdenv.QodanaDockerEnv, "true")
				} else {
					err := os.Unsetenv(qdenv.QodanaDockerEnv)
					if err != nil {
						t.Fatal(err)
					}
				}

				usedRepositoryRoot := ""
				if tc.useRepositoryRoot {
					usedRepositoryRoot = repositoryRoot
				} else {
					usedRepositoryRoot = projectDir
				}

				commonCtx := commoncontext.Compute(
					"",
					"",
					"jetbrains/qodana-dotnet:latest",
					"",
					cacheDir,
					resultsDir,
					"",
					"",
					false,
					projectDir,
					usedRepositoryRoot,
					"",
				)

				err = os.WriteFile(filepath.Join(projectDir, "qodana.yml"), []byte(tc.qodanaYaml), 0o600)
				if err != nil {
					t.Fatal(err)
				}
				qConfig := qdyaml.TestOnlyLoadLocalNotEffectiveQodanaYaml(projectDir, "qodana.yml")

				context := corescan.CreateContext(
					platformcmd.CliOptions{
						Property:    tc.cliProperties,
						CoverageDir: qdcontainer.DataCoverageDir,
						AnalysisId:  "FAKE",
					},
					commonCtx,
					startup.PreparedHost{
						IdeDir:            "",
						QodanaUploadToken: "",
						Prod: product.Product{
							BaseScriptName: "rider",
							Code:           "QDNET",
							Version:        "2023.3",
						},
					},
					corescan.YamlConfig(qConfig),
					"",
				)
				actual := GetScanProperties(context)
				assert.Equal(t, tc.expected, actual)
			},
		)
	}
	err = os.RemoveAll(projectDir)
	if err != nil {
		t.Fatal(err)
	}
}

func TestPluginProperties_ReceiveYamlCommonPropertyOverrides(t *testing.T) {
	context := corescan.ContextBuilder{
		ConfigDir: filepath.Join(t.TempDir(), "config"),
		LogDir:    filepath.Join(t.TempDir(), "log"),
		CacheDir:  filepath.Join(t.TempDir(), "cache"),
		Prod: product.Product{
			Version: "2023.3",
		},
		QodanaYamlConfig: corescan.YamlConfig(qdyaml.QodanaYaml{
			Properties: map[string]string{
				"idea.config.path": ".qodana/config/idea",
			},
		}),
	}.Build()

	pluginProperties := GetInstallPluginsProperties(context)
	scanProperties := GetScanProperties(context)
	expected := "-Didea.config.path=.qodana/config/idea"
	assert.Contains(t, pluginProperties, expected)
	assert.Contains(t, scanProperties, expected)
}

// Every revision of a full history in a container is a full analysis, not a diff from the start commit.
func TestFullHistoryIterationIsNotADiff(t *testing.T) {
	c := corescan.ContextBuilder{
		Analyser:    product.JvmLinter.DockerAnalyzer(),
		ResultsDir:  t.TempDir(),
		FullHistory: true,
		Commit:      "0123456789abcdef0123456789abcdef01234567",
		DiffEnd:     "fedcba9876543210fedcba9876543210fedcba98",
		Script:      "default",
	}.Build()
	assert.Contains(t, GetIdeArgs(c), "--diff-start", "without the iteration the container gets a diff")

	args := GetIdeArgs(c.WithVcsEnvForFullHistoryAnalysisIteration("https://example.com/repo.git", "main", "abc"))
	assert.NotContains(t, args, "--diff-start")
	assert.NotContains(t, args, "--diff-end")
}

// The intermediate runs of a diff must not apply fixesStrategy of qodana.yaml, which the linter reads without
// an argument.
func TestIntermediateDiffRunsApplyNoFixes(t *testing.T) {
	c := corescan.ContextBuilder{
		ResultsDir: t.TempDir(),
		LogDir:     t.TempDir(),
		ApplyFixes: true,
		Analyser:   product.JvmLinter.NativeAnalyzer(),
		Prod:       product.Product{Version: "2025.3"},
	}.Build()
	for name, stage := range map[string]corescan.Context{
		"scoped start":       c.FirstStageOfScopedScript("scope"),
		"reversed-scope new": c.FirstStageOfReverseScopedScript("scope"),
		"reversed-scope old": c.SecondStageOfReverseScopedScript("scope", "start.sarif.json"),
	} {
		t.Run(name, func(t *testing.T) {
			args := GetIdeArgs(stage)
			i := slices.Index(args, "--fixes-strategy")
			require.NotEqual(t, -1, i, "--fixes-strategy in %v", args)
			require.Less(t, i+1, len(args), "a value of --fixes-strategy in %v", args)
			assert.Equal(t, "none", args[i+1])
			assert.NotContains(t, args, "--apply-fixes")
		})
	}
}
