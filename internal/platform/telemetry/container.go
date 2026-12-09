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

package telemetry

import (
	"cmp"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
)

// A linter container started by the CLI does not send statistics: its CLI hands what only it knows (the
// configuration, the license, the start commit of the diff it runs, the bootstrap and the precise finish reason)
// over to the starting CLI through a file in the mounted cache dir, so a run is reported once, in one session.
const handoverEnv = "QODANA_STATISTICS_FILE"

// handoverName is random: a file left in a kept cache dir by a crashed run is never taken for the file of this one.
var handoverName = "qodana-statistics-" + uuid.NewString() + ".json"

// containerSteps are the events a linter container hands over, containerFailures the ones its run may stop at, see
// stopsRun. A linter container runs a diff itself, so it hands its incremental steps over.
var (
	containerSteps = []string{
		configResolved, configFailed, licenseObtained, licenseRejected, gitDiffSucceeded, gitDiffFailed,
		incrementalScopeResolved, incrementalScopeFailed, incrementalCheckoutFailed, incrementalScanFinished,
		bootstrapSucceeded, bootstrapFailed, reportPublished, publishFailed,
	}
	containerFailures = []string{
		configFailed, licenseRejected, gitDiffFailed, incrementalScopeFailed, incrementalCheckoutFailed, bootstrapFailed,
	}
	// repeatedSteps are recorded for each step of a diff, the other events of a container once per run
	repeatedSteps = []string{incrementalScanFinished}
)

// stopsRun tells that the run stops at a failed step of a container, as a native one does. An expired license is
// told by the exit code of the analysis, as a native one is.
func stopsRun(e event) bool {
	switch {
	case !slices.Contains(containerFailures, e.Id):
		return false
	case e.Id == licenseRejected:
		return e.Data["reason"] != "expired"
	}
	return true
}

// handoverVersion changes with the format of the handover file: the CLI of a linter image is of another release.
const handoverVersion = 1

type handover struct {
	Version   int     `json:"version"`
	Events    []event `json:"events"`
	ProjectId string  `json:"projectId,omitempty"`
	OrgId     string  `json:"orgId,omitempty"`
	Reason    string  `json:"reason"`
	// AnalysisReason is how the analysis of the container ended, empty from a linter image of an older release
	AnalysisReason string `json:"analysisReason,omitempty"`
	// AnalysisMs is the time its linter ran, LinterStartedAt the Unix time in milliseconds of its first run, if it
	// ran: a linter image of an older release tells neither
	AnalysisMs      *int64 `json:"analysisMs,omitempty"`
	LinterStartedAt *int64 `json:"linterStartedAt,omitempty"`
	// FixesStrategy is the fixes its linter applies, which this CLI doesn't know without the configuration: empty
	// from a linter image of an older release
	FixesStrategy string `json:"fixesStrategy,omitempty"`
	Allowed       bool   `json:"allowed"`
}

// AllowContainer forbids sending the run of a linter container which gets a license-only token, also one given
// with --env, which this CLI does not check: the container sends nothing then, nor hands anything over.
func AllowContainer(env []string) {
	Allow(!isLicenseOnly(env))
}

// ContainerEnv returns the environment variable for a linter container started by this run.
func ContainerEnv(containerCacheDir string) string {
	mu.Lock()
	defer mu.Unlock()
	if !enabled {
		return doNotTrackEnv + "=1"
	}
	return handoverEnv + "=" + path.Join(containerCacheDir, handoverName)
}

// CollectFromContainer adds what the CLI in the finished linter container handed over to this run. A run starts
// a container for each analyzed commit, their license events are the same.
func CollectFromContainer(cacheDir string) {
	h, ok := readHandover(filepath.Join(cacheDir, handoverName))
	mu.Lock()
	defer mu.Unlock()
	containerRunning = false
	if !ok {
		// forget what the previous container told, as a container which hands its run over does: the exit code of
		// this one tells how it ended. The time its linter ran is unknown
		linterTimeMissing, analysisReason, knownReason = true, "", ""
		return
	}
	if !enabled {
		return
	}
	for _, e := range h.Events {
		repeated := slices.Contains(repeatedSteps, e.Id)
		if repeated || !slices.ContainsFunc(events, func(tracked event) bool { return tracked.Id == e.Id }) {
			events = append(events, e)
		}
		// the run stops at the failed step whatever this run does after the container
		if stopsRun(e) {
			failedStage = e.Id
		}
		// the container runs the diff
		if bucket, ok := e.Data["changed_files"].(string); ok && e.Id == incrementalScopeResolved {
			changedFiles = bucket
		}
	}
	// a full-history run starts a container for each commit: the linter time is their sum
	if h.AnalysisMs == nil {
		linterTimeMissing = true
	} else {
		linterTime += time.Duration(*h.AnalysisMs) * time.Millisecond
	}
	if h.LinterStartedAt != nil {
		started := time.UnixMilli(*h.LinterStartedAt)
		if firstLinterRun.IsZero() || started.Before(firstLinterRun) {
			firstLinterRun = started
		}
	}
	if h.FixesStrategy != "" {
		for _, e := range events {
			if e.Id == analysisStarted {
				e.Data["fixes_strategy"] = h.FixesStrategy
			}
		}
	}
	projectId, orgId = cmp.Or(h.ProjectId, projectId), cmp.Or(h.OrgId, orgId)
	// the reason of the last container: a failure is more precise than its exit code, a success is no failure
	knownReason = ""
	if !isSuccess(h.Reason) {
		knownReason = h.Reason
	}
	analysisReason = h.AnalysisReason
	// an upload fails after the analysis, which is recorded after the container: the run stops at the upload
	uploadFailed := slices.ContainsFunc(h.Events, func(e event) bool { return e.Id == publishFailed })
	if h.Reason == ReasonUploadFailed && uploadFailed {
		failedStage = publishFailed
	}
	allowed = allowed && h.Allowed
}

// readHandover reads the handover file of a container and removes it. A container killed during the analysis, like
// out of memory, hands nothing over, one of an image of another release hands another format over.
func readHandover(file string) (handover, bool) {
	var h handover
	content, err := os.ReadFile(file)
	if err != nil {
		return h, false
	}
	_ = os.Remove(file)
	if err := json.Unmarshal(content, &h); err != nil {
		log.Debugf("Failed to read statistics of the linter container: %v", err)
		return h, false
	}
	if h.Version != handoverVersion {
		log.Debugf("Statistics of the linter container are of version %d, not %d", h.Version, handoverVersion)
		return h, false
	}
	return h, true
}

func handoverFile() string {
	return os.Getenv(handoverEnv)
}

func handOver(file string, h handover) {
	h.Version = handoverVersion
	var steps []event
	for _, e := range h.Events {
		if slices.Contains(containerSteps, e.Id) {
			steps = append(steps, e)
		}
	}
	h.Events = steps
	content, err := json.Marshal(h)
	if err == nil {
		err = os.WriteFile(file, content, 0o644)
	}
	if err != nil {
		log.Debugf("Failed to hand the statistics over: %v", err)
	}
}
