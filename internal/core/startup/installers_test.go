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

package startup

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/JetBrains/qodana-cli/internal/foundation/fs"
	"github.com/JetBrains/qodana-cli/internal/platform/msg"
	"github.com/JetBrains/qodana-cli/internal/platform/product"
	"github.com/JetBrains/qodana-cli/internal/platform/telemetry"
	"github.com/JetBrains/qodana-cli/internal/platform/utils"
	"github.com/JetBrains/qodana-cli/internal/testutil/mockexe"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
)

func TestGetIde(t *testing.T) {
	product.RequireNightlyAuth(t)

	for _, linter := range product.AllNativeLinters {
		if linter.ProductCode != product.QDCPP {
			if product.IsReleased {
				ide, _ := getIde(linter.NativeAnalyzer())
				if ide == nil {
					t.Fail()
				}
			} else {
				eap, _ := getIde(&product.NativeAnalyzer{Linter: linter, Eap: true})
				if eap == nil {
					t.Fail()
				}
			}
		}
	}
}

func TestSelectLatestCompatibleReleaseHonorsVersionOverride(t *testing.T) {
	defaultVersion, otherVersion := product.ReleaseVersion, "2099.1"
	feed := &Product{Releases: []ReleaseInfo{
		{MajorVersion: &defaultVersion, Type: product.EapVer},
		{MajorVersion: &otherVersion, Type: product.EapVer},
		{MajorVersion: &otherVersion, Type: product.ReleaseVer},
	}}

	t.Setenv("QD_PRODUCT_INTERNAL_VERSION", "")
	if got := selectLatestCompatibleRelease(feed, product.EapVer); got != &feed.Releases[0] {
		t.Fatalf("native linter selection should default to %s EAP", defaultVersion)
	}
	t.Setenv("QD_PRODUCT_INTERNAL_VERSION", otherVersion)
	if got := selectLatestCompatibleRelease(feed, product.EapVer); got != &feed.Releases[1] {
		t.Fatalf("native linter selection should use requested version %s EAP", otherVersion)
	}
}

func TestDownloadAndInstallIDE(t *testing.T) {
	product.RequireNightlyAuth(t)
	linters := []product.Linter{product.GoLinter}
	for _, linter := range linters {
		DownloadAndInstallIDE(linter, t)
	}
}

func DownloadAndInstallIDE(linter product.Linter, t *testing.T) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	tempDir := filepath.Join(homeDir, ".qodana_scan_", "ideTest")
	err = os.RemoveAll(tempDir)
	if err != nil {
		msg.ErrorMessage("Cannot remove previous temp dir: %s", err)
		t.Fail()
	}

	err = os.MkdirAll(tempDir, 0755)
	if err != nil {
		msg.ErrorMessage("Cannot create temp dir: %s", err)
		t.Fail()
	}

	analyzer := linter.NativeAnalyzer()
	ide := downloadAndInstallIDE(analyzer, tempDir, nil)

	if ide == "" {
		msg.ErrorMessage("Cannot install %s", linter.Name)
		t.Fail()
	}
	prodInfo, err := product.ReadIdeProductInfo(ide)
	if err != nil || prodInfo == nil {
		t.Fatalf("Failed to read IDE product info: %v", err)
	}
	prod := product.GuessProduct(ide, analyzer)

	prepareCustomPlugins(prod)
	disabledPluginsFilePath := prod.DisabledPluginsFilePath()
	if _, err := os.Stat(disabledPluginsFilePath); err != nil {
		t.Fatalf("Cannot find disabled plugins file: %s", disabledPluginsFilePath)
	}

	customPluginsFilePath := prod.CustomPluginsPath()
	if _, err := os.Stat(customPluginsFilePath); err != nil {
		t.Fatalf("Cannot find custom plugins folder: %s", customPluginsFilePath)
	}
}

// Create a target directory for extraction
func TestInstallIdeFromZip(t *testing.T) {
	tests := []struct {
		name       string
		useSymlink bool
		dirPattern string
	}{
		{
			name:       "regular directory",
			useSymlink: false,
			dirPattern: "qodana_test",
		},
		{
			name:       "symlink directory",
			useSymlink: true,
			dirPattern: "qodana_test",
		},
		{
			name:       "arch path with space",
			useSymlink: true,
			dirPattern: "qodana _test",
		},
	}

	for _, tt := range tests {
		t.Run(
			tt.name, func(t *testing.T) {
				// Create a temporary directory for the test
				tempDir, err := os.MkdirTemp("", tt.dirPattern)
				if err != nil {
					t.Fatalf("Failed to create temporary directory: %v", err)
				}
				defer func(path string) {
					_ = os.RemoveAll(path)
				}(tempDir)

				// Create a source directory with test files
				sourceDir := filepath.Join(tempDir, "source")
				err = os.MkdirAll(sourceDir, 0755)
				if err != nil {
					t.Fatalf("Failed to create source directory: %v", err)
				}

				// Create a test file in the source directory
				testFilePath := filepath.Join(sourceDir, "test.txt")
				err = os.WriteFile(testFilePath, []byte("test content"), 0644)
				if err != nil {
					t.Fatalf("Failed to create test file: %v", err)
				}

				// Create an archive file from the source directory
				zipFilePath := filepath.Join(tempDir, "test.tar.gz")
				cmd := exec.Command("tar", "-cf", zipFilePath, "-C", sourceDir, ".")
				output, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("Failed to create archive file: %v, output: %s", err, string(output))
				}

				// Create a target directory for extraction
				targetDir := filepath.Join(tempDir, "target")
				if tt.useSymlink {
					err := os.MkdirAll(targetDir, 0755)
					if err != nil {
						t.Fatalf("Failed to create folder for symlink: %v", err)
					}
					symlinkDir := filepath.Join(tempDir, "symlink")
					if err := os.Symlink(targetDir, symlinkDir); err != nil {
						t.Fatalf("Failed to create symlink: %v", err)
					}
					targetDir = filepath.Join(symlinkDir, "target")
				}

				// Call the function under test
				err = installIdeFromZip(zipFilePath, targetDir)
				if err != nil {
					t.Fatalf("installIdeFromZip failed: %v", err)
				}

				// Verify that the file was extracted correctly
				extractedFilePath := filepath.Join(targetDir, "test.txt")
				stat, err := os.Stat(extractedFilePath)
				if errors.Is(err, os.ErrNotExist) {
					t.Fatalf("Expected file %s was not extracted", extractedFilePath)
				}
				if runtime.GOOS == "windows" {
					if stat.Mode().Perm() != 0666 {
						t.Errorf("Expected file permissions 0666, got %v", stat.Mode().Perm())
					}
				} else {
					if stat.Mode().Perm() != 0755 {
						t.Errorf("Expected file permissions 0755, got %v", stat.Mode().Perm())
					}
				}

				// Verify the content of the extracted file
				content, err := os.ReadFile(extractedFilePath)
				if err != nil {
					t.Fatalf("Failed to read extracted file: %v", err)
				}
				if string(content) != "test content" {
					t.Fatalf(
						"Extracted file content does not match. Expected 'test content', got '%s'",
						string(content),
					)
				}
			},
		)
	}
}

func sampleArchive(t *testing.T) string {
	tempdir := t.TempDir()
	archivePath := filepath.Join(tempdir, "example.tar.gz")
	out, err := os.Create(archivePath)
	assert.NoError(t, err)
	defer func() {
		assert.NoError(t, out.Close())
	}()

	gw := gzip.NewWriter(out)
	defer func() {
		assert.NoError(t, gw.Close())
	}()
	tw := tar.NewWriter(gw)
	defer func() {
		assert.NoError(t, tw.Close())
	}()

	exampleFile := filepath.Join(tempdir, "example.txt")
	err = fs.AppendToFile(exampleFile, "Hello world")
	assert.NoError(t, err)

	exampleFileData, err := os.Open(exampleFile)
	defer func() {
		assert.NoError(t, exampleFileData.Close())
	}()
	assert.NoError(t, err)

	exampleFileStat, err := exampleFileData.Stat()
	assert.NoError(t, err)
	exampleFileTarHeader, err := tar.FileInfoHeader(exampleFileStat, "")
	assert.NoError(t, err)

	err = tw.WriteHeader(exampleFileTarHeader)
	assert.NoError(t, err)

	_, err = io.Copy(tw, exampleFileData)
	assert.NoError(t, err)

	return archivePath
}

func TestExtractArchive(t *testing.T) {
	archive := sampleArchive(t)

	tempDir := t.TempDir()
	targetDir := filepath.Join(tempDir, "extracted")
	err := extractArchive(archive, targetDir, 0)
	assert.NoError(t, err)

	assert.DirExists(t, targetDir)

	exampleFile := filepath.Join(targetDir, "example.txt")
	assert.FileExists(t, exampleFile)

	contents, err := os.ReadFile(exampleFile)
	assert.NoError(t, err)
	assert.Equal(t, string(contents), "Hello world")
}

func TestExtractArchiveBadPath(t *testing.T) {
	archive := sampleArchive(t)

	tempDir := t.TempDir()
	targetDir := filepath.Join(tempDir, "extracted")

	t.Setenv("PATH", "")
	err := extractArchive(archive, targetDir, 0)
	assert.Error(t, err)
}

func TestExtractArchiveTruncated(t *testing.T) {
	archive := sampleArchive(t)
	data, err := os.ReadFile(archive)
	assert.NoError(t, err)
	assert.NoError(t, os.WriteFile(archive, data[:len(data)/2], 0o644))

	targetDir := filepath.Join(t.TempDir(), "truncated-target")
	assert.NoError(t, os.MkdirAll(targetDir, 0o755))
	marker := filepath.Join(targetDir, "marker.txt")
	assert.NoError(t, os.WriteFile(marker, []byte("keep"), 0o644))

	err = extractArchive(archive, targetDir, 0)

	assert.ErrorContains(t, err, "tar exited with code")
	assert.FileExists(t, marker, "existing target dir must stay untouched when extraction fails")
	leftovers, globErr := filepath.Glob(filepath.Join(os.TempDir(), "truncated-target-*.partial"))
	assert.NoError(t, globErr)
	assert.Empty(t, leftovers)
}

func TestIsCustomPluginsCacheValid(t *testing.T) {
	pluginsUrl := "https://example.com/qodana-QDJVM-262.9643.87-custom-plugins.zip"

	seedCache := func(t *testing.T, targetDir string, url string, withPlugin bool) {
		t.Helper()
		pluginsDir := filepath.Join(targetDir, "custom-plugins")
		assert.NoError(t, os.MkdirAll(pluginsDir, 0o755))
		if withPlugin {
			assert.NoError(t, os.WriteFile(filepath.Join(pluginsDir, "plugin.jar"), []byte("jar"), 0o644))
		}
		assert.NoError(t, os.WriteFile(filepath.Join(targetDir, "disabled_plugins.txt"), []byte("id\n"), 0o644))
		assert.NoError(t, os.WriteFile(filepath.Join(targetDir, customPluginsSourceFile), []byte(url), 0o644))
	}

	t.Run("missing cache", func(t *testing.T) {
		assert.False(t, isCustomPluginsCacheValid(t.TempDir(), pluginsUrl))
	})

	t.Run("valid cache", func(t *testing.T) {
		targetDir := t.TempDir()
		seedCache(t, targetDir, pluginsUrl, true)
		assert.True(t, isCustomPluginsCacheValid(targetDir, pluginsUrl))
	})

	t.Run("url mismatch", func(t *testing.T) {
		targetDir := t.TempDir()
		seedCache(t, targetDir, pluginsUrl, true)
		assert.False(t, isCustomPluginsCacheValid(targetDir, pluginsUrl+"-other"))
	})

	t.Run("legacy cache without source marker", func(t *testing.T) {
		targetDir := t.TempDir()
		assert.NoError(t, os.MkdirAll(filepath.Join(targetDir, "custom-plugins"), 0o755))
		assert.NoError(t, os.WriteFile(filepath.Join(targetDir, "custom-plugins", "plugin.jar"), []byte("jar"), 0o644))
		assert.NoError(t, os.WriteFile(filepath.Join(targetDir, "disabled_plugins.txt"), []byte("id\n"), 0o644))
		assert.False(t, isCustomPluginsCacheValid(targetDir, pluginsUrl))
	})

	t.Run("empty custom-plugins directory", func(t *testing.T) {
		targetDir := t.TempDir()
		seedCache(t, targetDir, pluginsUrl, false)
		assert.False(t, isCustomPluginsCacheValid(targetDir, pluginsUrl))
	})

	t.Run("custom-plugins is a file", func(t *testing.T) {
		targetDir := t.TempDir()
		assert.NoError(t, os.WriteFile(filepath.Join(targetDir, "custom-plugins"), []byte("not-a-dir"), 0o644))
		assert.NoError(t, os.WriteFile(filepath.Join(targetDir, "disabled_plugins.txt"), []byte("id\n"), 0o644))
		assert.NoError(t, os.WriteFile(filepath.Join(targetDir, customPluginsSourceFile), []byte(pluginsUrl), 0o644))
		assert.False(t, isCustomPluginsCacheValid(targetDir, pluginsUrl))
	})
}

func TestGetPluginsURL(t *testing.T) {
	assert.Equal(t, "https://example.com/ide-custom-plugins.zip", getPluginsURL("https://example.com/ide.sit"))
	assert.Equal(t, "https://example.com/ide-custom-plugins.zip", getPluginsURL("https://example.com/ide-aarch64.sit"))
	assert.Equal(t, "https://example.com/ide-custom-plugins.zip", getPluginsURL("https://example.com/ide.win.zip"))
	assert.Equal(t, "https://example.com/ide-custom-plugins.zip", getPluginsURL("https://example.com/ide.tar.gz"))
}

func captureLogWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logBuf bytes.Buffer
	prevOut := log.StandardLogger().Out
	prevLevel := log.GetLevel()
	log.SetOutput(&logBuf)
	log.SetLevel(log.WarnLevel)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetLevel(prevLevel)
	})
	return &logBuf
}

// malformedPluginsZipPartialExtract builds a zip whose first member extracts cleanly
// and whose second member is truncated, so bsdtar exits non-zero after creating
// custom-plugins/disabled_plugins.txt.
func malformedPluginsZipPartialExtract(t *testing.T) []byte {
	t.Helper()
	localFile := func(name string, data []byte, truncate bool) []byte {
		nameBytes := []byte(name)
		crc := crc32.ChecksumIEEE(data)
		header := make([]byte, 30)
		binary.LittleEndian.PutUint32(header[0:], 0x04034b50)
		binary.LittleEndian.PutUint16(header[8:], 0) // stored
		binary.LittleEndian.PutUint32(header[14:], crc)
		binary.LittleEndian.PutUint32(header[18:], uint32(len(data)))
		binary.LittleEndian.PutUint32(header[22:], uint32(len(data)))
		binary.LittleEndian.PutUint16(header[26:], uint16(len(nameBytes)))
		out := append(append(header, nameBytes...), data...)
		if truncate {
			keep := 30 + len(nameBytes) + max(1, len(data)/3)
			return out[:keep]
		}
		return out
	}
	var out []byte
	out = append(out, localFile("custom-plugins/disabled_plugins.txt", []byte("id\n"), false)...)
	out = append(out, localFile("custom-plugins/plugin.jar", bytes.Repeat([]byte("J"), 200), true)...)
	return out
}

func TestDownloadCustomPlugins(t *testing.T) {
	//goland:noinspection GoBoolExpressions
	if runtime.GOOS != "darwin" {
		t.Skip("downloadCustomPlugins uses macOS tar zip extraction")
	}

	// Create a zip archive containing custom-plugins/disabled_plugins.txt
	archiveDir := t.TempDir()
	archivePath := filepath.Join(archiveDir, "plugins.zip")
	zipFile, err := os.Create(archivePath)
	assert.NoError(t, err)
	zw := zip.NewWriter(zipFile)
	w, err := zw.Create("custom-plugins/disabled_plugins.txt")
	assert.NoError(t, err)
	_, err = w.Write([]byte("disabled.plugin.id\n"))
	assert.NoError(t, err)
	assert.NoError(t, zw.Close())
	assert.NoError(t, zipFile.Close())

	archiveBytes, err := os.ReadFile(archivePath)
	assert.NoError(t, err)

	var downloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(archiveBytes)))
		_, _ = w.Write(archiveBytes)
	}))
	defer server.Close()

	// downloadCustomPlugins is only called on macOS, where IDE URLs use .sit extensions.
	// DownloadFile issues HEAD then GET, so one logical download is two HTTP requests.
	t.Run(".sit", func(t *testing.T) {
		downloads.Store(0)
		targetDir := filepath.Join(t.TempDir(), "plugins")
		err := downloadCustomPlugins(server.URL+"/ide.sit", targetDir, nil)
		assert.NoError(t, err)
		assert.FileExists(t, filepath.Join(targetDir, "disabled_plugins.txt"))
		assert.FileExists(t, filepath.Join(targetDir, customPluginsSourceFile))
		assert.NoFileExists(t, filepath.Join(targetDir, "custom-plugins.zip"))
		assert.Equal(t, int32(2), downloads.Load())

		err = downloadCustomPlugins(server.URL+"/ide.sit", targetDir, nil)
		assert.NoError(t, err)
		assert.Equal(t, int32(2), downloads.Load(), "second call should use cache")
	})
	t.Run("-aarch64.sit", func(t *testing.T) {
		downloads.Store(0)
		targetDir := filepath.Join(t.TempDir(), "plugins")
		err := downloadCustomPlugins(server.URL+"/ide-aarch64.sit", targetDir, nil)
		assert.NoError(t, err)
		assert.FileExists(t, filepath.Join(targetDir, "disabled_plugins.txt"))
		assert.Equal(t, int32(2), downloads.Load())
	})
	t.Run("re-downloads when url changes", func(t *testing.T) {
		downloads.Store(0)
		targetDir := filepath.Join(t.TempDir(), "plugins")
		assert.NoError(t, downloadCustomPlugins(server.URL+"/ide-262.1.sit", targetDir, nil))
		assert.Equal(t, int32(2), downloads.Load())

		assert.NoError(t, downloadCustomPlugins(server.URL+"/ide-262.2.sit", targetDir, nil))
		assert.Equal(t, int32(4), downloads.Load())
		source, err := os.ReadFile(filepath.Join(targetDir, customPluginsSourceFile))
		assert.NoError(t, err)
		assert.Equal(t, server.URL+"/ide-262.2-custom-plugins.zip", strings.TrimSpace(string(source)))
	})
	t.Run("keeps previous cache when download fails", func(t *testing.T) {
		targetDir := filepath.Join(t.TempDir(), "plugins")
		assert.NoError(t, downloadCustomPlugins(server.URL+"/ide-262.1.sit", targetDir, nil))
		assert.FileExists(t, filepath.Join(targetDir, "disabled_plugins.txt"))
		assert.DirExists(t, filepath.Join(targetDir, "custom-plugins"))

		failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "unavailable", http.StatusInternalServerError)
		}))
		defer failing.Close()

		logBuf := captureLogWarnings(t)
		err := downloadCustomPlugins(failing.URL+"/ide-262.2.sit", targetDir, nil)
		assert.Error(t, err)
		assert.Contains(t, logBuf.String(), "keeping previously cached plugins")
		assert.FileExists(t, filepath.Join(targetDir, "disabled_plugins.txt"))
		assert.DirExists(t, filepath.Join(targetDir, "custom-plugins"))
		source, readErr := os.ReadFile(filepath.Join(targetDir, customPluginsSourceFile))
		assert.NoError(t, readErr)
		assert.Equal(t, server.URL+"/ide-262.1-custom-plugins.zip", strings.TrimSpace(string(source)))
		assert.NoFileExists(t, filepath.Join(targetDir, "custom-plugins.old"))
		matches, globErr := filepath.Glob(filepath.Join(targetDir, "custom-plugins.*.partial"))
		assert.NoError(t, globErr)
		assert.Empty(t, matches)
	})
	t.Run("logs failure on first install", func(t *testing.T) {
		failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "unavailable", http.StatusInternalServerError)
		}))
		defer failing.Close()

		logBuf := captureLogWarnings(t)
		err := downloadCustomPlugins(failing.URL+"/ide.sit", filepath.Join(t.TempDir(), "plugins"), nil)
		assert.Error(t, err)
		assert.Contains(t, logBuf.String(), "Failed to update custom plugins")
		assert.NotContains(t, logBuf.String(), "keeping previously cached plugins")
	})
	t.Run("logs failure when archive is corrupt", func(t *testing.T) {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			payload := []byte("not-a-zip")
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload)
		}))
		defer bad.Close()

		logBuf := captureLogWarnings(t)
		err := downloadCustomPlugins(bad.URL+"/ide.sit", filepath.Join(t.TempDir(), "plugins"), nil)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "tar: exit code")
		assert.Contains(t, logBuf.String(), "Failed to update custom plugins")
		assert.NotContains(t, logBuf.String(), "keeping previously cached plugins")
	})
	t.Run("rejects partial extract from malformed archive", func(t *testing.T) {
		// First local-file entry is intact; second is truncated so bsdtar exits
		// non-zero after already writing custom-plugins/disabled_plugins.txt.
		payload := malformedPluginsZipPartialExtract(t)
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload)
		}))
		defer bad.Close()

		targetDir := filepath.Join(t.TempDir(), "plugins")
		logBuf := captureLogWarnings(t)
		err := downloadCustomPlugins(bad.URL+"/ide.sit", targetDir, nil)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "tar: exit code")
		assert.Contains(t, logBuf.String(), "Failed to update custom plugins")
		assert.NoFileExists(t, filepath.Join(targetDir, customPluginsSourceFile))
		assert.NoDirExists(t, filepath.Join(targetDir, "custom-plugins"))
	})
	t.Run("removes stale staging directories", func(t *testing.T) {
		targetDir := filepath.Join(t.TempDir(), "plugins")
		assert.NoError(t, os.MkdirAll(targetDir, 0o755))
		stale := filepath.Join(targetDir, "custom-plugins.12345.partial")
		assert.NoError(t, os.MkdirAll(filepath.Join(stale, "junk"), 0o755))
		assert.NoError(t, os.WriteFile(filepath.Join(stale, "junk", "x"), []byte("x"), 0o644))

		assert.NoError(t, downloadCustomPlugins(server.URL+"/ide.sit", targetDir, nil))
		matches, err := filepath.Glob(filepath.Join(targetDir, "custom-plugins.*.partial"))
		assert.NoError(t, err)
		assert.Empty(t, matches)
		assert.FileExists(t, filepath.Join(targetDir, customPluginsSourceFile))
	})
	t.Run("aborts when previous plugins cannot be removed", func(t *testing.T) {
		targetDir := filepath.Join(t.TempDir(), "plugins")
		assert.NoError(t, downloadCustomPlugins(server.URL+"/ide-262.1.sit", targetDir, nil))
		oldMarker, err := os.ReadFile(filepath.Join(targetDir, customPluginsSourceFile))
		assert.NoError(t, err)

		// Leftover backup that cannot be deleted blocks the update before any swap.
		backupPlugins := filepath.Join(targetDir, "custom-plugins.old")
		nested := filepath.Join(backupPlugins, "nested")
		assert.NoError(t, os.MkdirAll(nested, 0o755))
		assert.NoError(t, os.WriteFile(filepath.Join(nested, "stuck.txt"), []byte("x"), 0o644))
		assert.NoError(t, os.Chmod(nested, 0o000))
		t.Cleanup(func() {
			_ = os.Chmod(nested, 0o755)
			_ = os.RemoveAll(backupPlugins)
		})

		logBuf := captureLogWarnings(t)
		err = downloadCustomPlugins(server.URL+"/ide-262.2.sit", targetDir, nil)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to remove leftover custom plugins backup")
		assert.Contains(t, logBuf.String(), "keeping previously cached plugins")
		source, readErr := os.ReadFile(filepath.Join(targetDir, customPluginsSourceFile))
		assert.NoError(t, readErr)
		assert.Equal(t, string(oldMarker), string(source), "URL marker must stay unchanged")
		assert.DirExists(t, filepath.Join(targetDir, "custom-plugins"))
	})
	t.Run("rolls back when old plugins cannot be deleted after swap", func(t *testing.T) {
		targetDir := filepath.Join(t.TempDir(), "plugins")
		assert.NoError(t, downloadCustomPlugins(server.URL+"/ide-262.1.sit", targetDir, nil))
		oldMarker, err := os.ReadFile(filepath.Join(targetDir, customPluginsSourceFile))
		assert.NoError(t, err)

		// Once moved to custom-plugins.old, this nested dir cannot be removed.
		nested := filepath.Join(targetDir, "custom-plugins", "nested")
		assert.NoError(t, os.MkdirAll(nested, 0o755))
		assert.NoError(t, os.WriteFile(filepath.Join(nested, "stuck.txt"), []byte("x"), 0o644))
		assert.NoError(t, os.Chmod(nested, 0o000))
		t.Cleanup(func() {
			_ = os.Chmod(filepath.Join(targetDir, "custom-plugins", "nested"), 0o755)
			_ = os.Chmod(filepath.Join(targetDir, "custom-plugins.old", "nested"), 0o755)
			_ = os.RemoveAll(filepath.Join(targetDir, "custom-plugins.old"))
		})

		logBuf := captureLogWarnings(t)
		err = downloadCustomPlugins(server.URL+"/ide-262.2.sit", targetDir, nil)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to remove previous custom plugins")
		assert.Contains(t, logBuf.String(), "keeping previously cached plugins")
		source, readErr := os.ReadFile(filepath.Join(targetDir, customPluginsSourceFile))
		assert.NoError(t, readErr)
		assert.Equal(t, string(oldMarker), string(source), "URL marker must stay unchanged")
		assert.DirExists(t, filepath.Join(targetDir, "custom-plugins", "nested"))
		assert.NoDirExists(t, filepath.Join(targetDir, "custom-plugins.old"))
	})
	t.Run("serializes concurrent downloads", func(t *testing.T) {
		var concurrentDownloads atomic.Int32
		var requests atomic.Int32
		countingServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if concurrentDownloads.Add(1) > 1 {
				t.Error("overlapping custom-plugins downloads")
			}
			defer concurrentDownloads.Add(-1)
			time.Sleep(200 * time.Millisecond)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(archiveBytes)))
			_, _ = w.Write(archiveBytes)
		}))
		defer countingServer.Close()

		targetDir := filepath.Join(t.TempDir(), "plugins")
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- downloadCustomPlugins(countingServer.URL+"/ide.sit", targetDir, nil)
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			assert.NoError(t, err)
		}
		// One logical download is HEAD+GET; the second waiter should reuse the cache.
		assert.Equal(t, int32(2), requests.Load())
		assert.FileExists(t, filepath.Join(targetDir, customPluginsSourceFile))
		assert.FileExists(t, filepath.Join(targetDir, customPluginsLockFile))
	})
}

func TestInstallIdeWindowsExe(t *testing.T) {
	//goland:noinspection GoBoolExpressions
	if runtime.GOOS != "windows" {
		t.Skip("installIdeWindowsExe is Windows-only")
	}

	tmpDir := t.TempDir()
	var invoked atomic.Bool
	fakeExe := mockexe.CreateMockExe(t, filepath.Join(tmpDir, "installer.exe"), func(ctx *mockexe.CallContext) int {
		invoked.Store(true)
		return 0
	})

	targetDir := filepath.Join(tmpDir, "installed")
	assert.NoError(t, os.MkdirAll(targetDir, 0o755))

	err := installIdeWindowsExe(fakeExe, targetDir)
	assert.NoError(t, err)
	assert.True(t, invoked.Load(), "installer mock was not invoked")
}

func TestInstallIdeWindowsExeNonZeroExit(t *testing.T) {
	//goland:noinspection GoBoolExpressions
	if runtime.GOOS != "windows" {
		t.Skip("installIdeWindowsExe is Windows-only")
	}

	tmpDir := t.TempDir()
	fakeExe := mockexe.CreateMockExe(t, filepath.Join(tmpDir, "installer.exe"), func(ctx *mockexe.CallContext) int {
		return 2
	})

	err := installIdeWindowsExe(fakeExe, filepath.Join(tmpDir, "installed"))
	assert.Error(t, err)
}

func TestGetIdeOfLinterWithoutNativeMode(t *testing.T) {
	info, reason := getIde(product.AndroidLinter.NativeAnalyzer())

	assert.Nil(t, info)
	assert.Equal(t, telemetry.LinterNativeUnsupported, reason)
}

func TestIsDiskFull(t *testing.T) {
	diskFull := &os.PathError{Op: "write", Path: "ide.tar.gz", Err: syscall.ENOSPC}
	for err, full := range map[error]bool{
		fmt.Errorf("error writing to file: %w", diskFull): true,
		// the checksum is downloaded next to the archive
		fmt.Errorf("error while downloading checksum for IDE: %w", diskFull):                                    true,
		errors.New("failed to extract: tar exited with code 2. Stderr: tar: idea/lib: No space left on device"): true,
		errors.New("cp.Copy: write idea.jar: The disk is full."):                                                true,
		errors.New("cp.Copy: write idea.jar: There is not enough space on the disk."):                           true,
		errors.New("connection reset"):                                                                          false,
		errors.New("checksums doesn't match"):                                                                   false,
	} {
		assert.Equal(t, full, isDiskFull(err), err)
	}
}

func TestHttpStatusOfFailedDownload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer server.Close()

	err := utils.DownloadFile(filepath.Join(t.TempDir(), "ide.tar.gz"), server.URL, "", nil)

	assert.Equal(t, http.StatusProxyAuthRequired, httpStatus(fmt.Errorf("error while downloading checksum: %w", err)))
	assert.Equal(t, 0, httpStatus(errors.New("connection refused")))
}
