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

package effectiveconfig

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JetBrains/qodana-cli/internal/platform/telemetry"
	"github.com/JetBrains/qodana-cli/internal/platform/utils"
	"github.com/stretchr/testify/assert"
)

// sharedCacheDir is the cache of every test: the Qodana JBR is unpacked into it once, its path is kept for the process.
var sharedCacheDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "effective-config-cache-")
	if err != nil {
		panic(err)
	}
	sharedCacheDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestSuccess(t *testing.T) {
	assert.Equal(t, true, utils.IsInstalled("java"))
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Failed to get working directory: %v", err)
	}

	testCases := []struct {
		testCaseName            string
		localQodanaYaml         string
		globalConfigurationsDir string
		globalConfigurationId   string
	}{
		{
			testCaseName:            "local and global input qodana yaml",
			localQodanaYaml:         "local/qodana.yaml",
			globalConfigurationsDir: "global",
			globalConfigurationId:   "main",
		},
		{
			testCaseName:    "only local input qodana yaml",
			localQodanaYaml: "local/qodana.yaml",
		},
		{
			testCaseName:            "only global input qodana yaml",
			globalConfigurationsDir: "global",
			globalConfigurationId:   "main",
		},
		{
			testCaseName: "no input qodana yaml",
		},
		{
			testCaseName:    "ide and linter defined in root and child qodana yaml",
			localQodanaYaml: "local/qodana.yaml",
		},
	}

	for _, tc := range testCases {
		t.Run(
			tc.testCaseName, func(t *testing.T) {
				testDataPath := filepath.Join(workingDir, "testdata", tc.testCaseName)
				configurationDir := filepath.Join(testDataPath, "configuration")
				if tc.localQodanaYaml != "" {
					tc.localQodanaYaml = filepath.Join(configurationDir, tc.localQodanaYaml)
				}
				if tc.globalConfigurationsDir != "" {
					tc.globalConfigurationsDir = filepath.Join(configurationDir, tc.globalConfigurationsDir)
				}

				effectiveConfigDir := t.TempDir()
				logDir := t.TempDir()
				cacheDir := sharedCacheDir

				configFiles, err := CreateEffectiveConfigFiles(
					cacheDir,
					tc.localQodanaYaml,
					tc.globalConfigurationsDir,
					tc.globalConfigurationId,
					effectiveConfigDir,
					logDir,
				)
				if err != nil {
					assert.FailNow(t, err.Error())
				}

				verifyDirectoriesContentEqual(t, filepath.Join(testDataPath, "expected"), configFiles.ConfigDir)

				isEmptyConfiguration := tc.globalConfigurationsDir == "" &&
					tc.globalConfigurationId == "" &&
					tc.localQodanaYaml == ""
				if !isEmptyConfiguration {
					effectiveConfig := isFileExists(configFiles.EffectiveQodanaYamlPath)
					assert.True(t, effectiveConfig)
				}
			},
		)
	}
}

func TestError(t *testing.T) {
	assert.Equal(t, true, utils.IsInstalled("java"))
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Failed to get working directory: %v", err)
	}

	testCases := []struct {
		testCaseName            string
		localQodanaYaml         string
		globalConfigurationsDir string
		globalConfigurationId   string
		// reason is the one of config.failed
		reason string
	}{
		{
			testCaseName:            "error no qodana-global-configurations yaml",
			reason:                  telemetry.ConfigGlobalMisconfigured,
			globalConfigurationsDir: "global",
			globalConfigurationId:   "main",
		},
		{
			testCaseName:            "error no global config id",
			reason:                  telemetry.ConfigGlobalMisconfigured,
			globalConfigurationsDir: "global",
		},
		{
			testCaseName:          "error no global config file",
			reason:                telemetry.ConfigGlobalMisconfigured,
			globalConfigurationId: "main",
		},
		{
			testCaseName:    "error ide and linter defined in inner qodana yaml only",
			reason:          telemetry.ConfigLinterMismatch,
			localQodanaYaml: "local/qodana.yaml",
		},
		{
			testCaseName:    "error local qodana yaml doesn't exist",
			reason:          telemetry.ConfigFileMissing,
			localQodanaYaml: "local/no-qodana.yaml",
		},
		{
			testCaseName:            "error global configurations file doesn't exist",
			reason:                  telemetry.ConfigGlobalMisconfigured,
			globalConfigurationsDir: "global",
			globalConfigurationId:   "main",
		},
		{
			testCaseName:            "error global configuration id doesn't exist",
			reason:                  telemetry.ConfigGlobalIdUnknown,
			globalConfigurationsDir: "global",
			globalConfigurationId:   "no-main",
		},
		{
			testCaseName:            "error global configuration qodana yaml doesn't exist",
			reason:                  telemetry.ConfigGlobalMisconfigured,
			globalConfigurationsDir: "global",
			globalConfigurationId:   "main",
		},
		{
			testCaseName:    "error inner qodana yaml doesnt exist",
			reason:          telemetry.ConfigImportMissing,
			localQodanaYaml: "local/qodana.yaml",
		},
		{
			testCaseName:    "error profile-path doesnt exist",
			reason:          telemetry.ConfigProfileMissing,
			localQodanaYaml: "local/qodana.yaml",
		},
		{
			testCaseName:    "error profile-base-path doesnt exist",
			reason:          telemetry.ConfigProfileMissing,
			localQodanaYaml: "local/qodana.yaml",
		},
		{
			testCaseName:    "error invalid yaml",
			localQodanaYaml: "local/qodana.yaml",
			reason:          telemetry.ConfigParseFailed,
		},
		{
			testCaseName:    "error inner profile doesnt exist",
			reason:          telemetry.ConfigProfileMissing,
			localQodanaYaml: "local/qodana.yaml",
		},
	}

	for _, tc := range testCases {
		t.Run(
			tc.testCaseName, func(t *testing.T) {
				testDataPath := filepath.Join(workingDir, "testdata", tc.testCaseName)
				configurationDir := filepath.Join(testDataPath, "configuration")
				if tc.localQodanaYaml != "" {
					tc.localQodanaYaml = filepath.Join(configurationDir, tc.localQodanaYaml)
				}
				if tc.globalConfigurationsDir != "" {
					tc.globalConfigurationsDir = filepath.Join(configurationDir, tc.globalConfigurationsDir)
				}

				effectiveConfigDir := t.TempDir()
				logDir := t.TempDir()
				cacheDir := sharedCacheDir

				configFiles, err := CreateEffectiveConfigFiles(
					cacheDir,
					tc.localQodanaYaml,
					tc.globalConfigurationsDir,
					tc.globalConfigurationId,
					effectiveConfigDir,
					logDir,
				)
				if err == nil {
					assert.FailNow(t, "Expected to fail with error")
				}
				assert.Equal(t, tc.reason, FailureReason(err), err)
				isEmptyConfigFiles := configFiles.ConfigDir == "" &&
					configFiles.EffectiveQodanaYamlPath == "" &&
					configFiles.LocalQodanaYamlPath == "" &&
					configFiles.QodanaConfigJsonPath == ""

				if !isEmptyConfigFiles {
					assert.FailNow(t, "Expected to fail with empty config files, files: %s", configFiles.ConfigDir)
				}
			},
		)
	}
}

func verifyDirectoriesContentEqual(t *testing.T, expectedDir string, actualDir string) {
	if _, err := os.Stat(actualDir); errors.Is(err, os.ErrNotExist) {
		t.Fatalf("actualDir does not exist: %s", actualDir)
	}
	// Collect files and directories from a given base directory.
	collectEntries := func(baseDir string) (map[string]os.FileInfo, error) {
		entries := make(map[string]os.FileInfo)
		err := filepath.Walk(
			baseDir, func(path string, info os.FileInfo, err error) error {
				if err != nil {
					return err
				}
				rel, err := filepath.Rel(baseDir, path)
				if err != nil {
					return err
				}
				entries[rel] = info
				return nil
			},
		)
		return entries, err
	}

	expectedEntries, err := collectEntries(expectedDir)
	if err != nil {
		t.Error(err)
	}
	actualEntries, err := collectEntries(actualDir)
	if err != nil {
		t.Error(err)
	}

	// Compare expected entries with actual entries.
	for rel, expectedInfo := range expectedEntries {
		if expectedInfo.Name() == ".gitkeep" {
			continue
		}
		actualInfo, ok := actualEntries[rel]
		if !ok {
			t.Errorf("file or directory missing: %s", filepath.Join(actualDir, rel))
		}

		if expectedInfo.IsDir() != actualInfo.IsDir() {
			t.Errorf("mismatched type for: %s", rel)
		}

		// If it's a file, compare its content.
		if !expectedInfo.IsDir() {
			expectedContent, err := os.ReadFile(filepath.Join(expectedDir, rel))
			if err != nil {
				t.Error(err)
			}
			actualContent, err := os.ReadFile(filepath.Join(actualDir, rel))
			if err != nil {
				t.Error(err)
			}
			assert.Equal(
				t,
				systemIndependentLinebreaks(string(expectedContent)),
				systemIndependentLinebreaks(string(actualContent)),
				"mismatched content for: %s",
				rel,
			)
		}
	}

	// Check for unexpected extra entries in actual directory.
	for rel := range actualEntries {
		if _, ok := expectedEntries[rel]; !ok {
			t.Errorf("unexpected file or directory found: %s", rel)
		}
	}
}

func systemIndependentLinebreaks(input string) string {
	input = strings.ReplaceAll(input, "\r\n", "\n")
	input = strings.ReplaceAll(input, "\r", "\n")
	return input
}
