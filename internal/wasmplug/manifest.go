// SPDX-License-Identifier: AGPL-3.0-or-later

// Package wasmplug runs third-party WebAssembly plugins inside a wazero
// sandbox with strict memory, CPU, KV-quota, and capability limits.
package wasmplug

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const (
	// APIVersion is the manifest api_version supported by this runtime.
	APIVersion = 1

	DefaultMemoryMB = 16
	MaxMemoryMB     = 256
	HeavyThreshold  = 32
)

var idRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)

var reservedIDs = map[string]bool{
	"kernel": true,
	"admin":  true,
	"api":    true,
	"ext":    true,
}

// Dependency declares another plugin required by a WASM plugin.
type Dependency struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
	Source  string `json:"source,omitempty"`
}

// Resources declares memory expectations for a WASM plugin.
type Resources struct {
	MemoryMB     int `json:"memory_mb,omitempty"`       // linear memory cap per instance (default 16, max 256)
	MinHostRAMMB int `json:"min_host_ram_mb,omitempty"` // advisory minimum container/host RAM
}

// Manifest is the parsed manifest.json of a third-party WASM plugin.
type Manifest struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Version        string          `json:"version"`
	APIVersion     int             `json:"api_version"`
	Description    string          `json:"description,omitempty"`
	Capabilities   []string        `json:"capabilities,omitempty"`
	Hooks          []string        `json:"hooks,omitempty"`
	Provides       []string        `json:"provides,omitempty"`
	Requires       []Dependency    `json:"requires,omitempty"`
	Resources      Resources       `json:"resources,omitempty"`
	SettingsSchema json.RawMessage `json:"settings_schema,omitempty"`
}

// ParseManifest decodes and validates manifest.json bytes.
func ParseManifest(b []byte) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("manifest: %w", err)
	}
	if !idRe.MatchString(m.ID) || reservedIDs[m.ID] {
		return Manifest{}, fmt.Errorf("manifest: invalid or reserved plugin id %q", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" {
		return Manifest{}, errors.New("manifest: name is required")
	}
	if strings.TrimSpace(m.Version) == "" {
		return Manifest{}, errors.New("manifest: version is required")
	}
	if m.APIVersion != APIVersion {
		return Manifest{}, fmt.Errorf("manifest: unsupported api_version %d (want %d)", m.APIVersion, APIVersion)
	}
	if m.Resources.MemoryMB < 0 || m.Resources.MemoryMB > MaxMemoryMB {
		return Manifest{}, fmt.Errorf("manifest: resources.memory_mb must be between 0 and %d", MaxMemoryMB)
	}
	if m.Resources.MinHostRAMMB < 0 {
		return Manifest{}, errors.New("manifest: resources.min_host_ram_mb must be >= 0")
	}
	if len(bytes.TrimSpace(m.SettingsSchema)) > 0 {
		var obj map[string]any
		if err := json.Unmarshal(m.SettingsSchema, &obj); err != nil || obj == nil {
			return Manifest{}, errors.New("manifest: settings_schema must be a JSON object")
		}
	}
	return m, nil
}

// EffectiveMemoryMB returns the linear memory limit in MiB for each instance.
func (m Manifest) EffectiveMemoryMB() int {
	if m.Resources.MemoryMB <= 0 {
		return DefaultMemoryMB
	}
	return m.Resources.MemoryMB
}

// MaxInFlight returns the concurrency cap: 1 for heavy plugins (>32 MiB), 2 otherwise.
func (m Manifest) MaxInFlight() int {
	if m.EffectiveMemoryMB() > HeavyThreshold {
		return 1
	}
	return 2
}

// HasCapability reports whether the manifest declares cap.
func (m Manifest) HasCapability(cap string) bool {
	for _, c := range m.Capabilities {
		if c == cap {
			return true
		}
	}
	return false
}

// ReadHostMemoryMB returns the container cgroup v2 memory limit (in MiB),
// falling back to /proc/meminfo MemTotal. Returns 0 if unavailable.
func ReadHostMemoryMB() int {
	if b, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		s := strings.TrimSpace(string(b))
		if s != "" && s != "max" {
			if v, err := strconv.ParseInt(s, 10, 64); err == nil && v > 0 {
				return int(v / (1024 * 1024))
			}
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if kb, err := strconv.ParseInt(fields[1], 10, 64); err == nil && kb > 0 {
						return int(kb / 1024)
					}
				}
			}
		}
	}
	return 0
}

// CheckResources returns advisory OOM warnings if the plugin's memory
// requirements exceed host/container capacity.
func CheckResources(hostRAMMB, existingWasmMB int, m Manifest) []string {
	if hostRAMMB <= 0 {
		return nil
	}
	var warnings []string
	if m.Resources.MinHostRAMMB > hostRAMMB {
		warnings = append(warnings, fmt.Sprintf(
			"plugin %q recommends at least %d MiB host RAM, but this container/host has %d MiB (OOM risk)",
			m.ID, m.Resources.MinHostRAMMB, hostRAMMB,
		))
	}
	totalWasm := existingWasmMB + m.EffectiveMemoryMB()
	if totalWasm*100 > hostRAMMB*40 {
		warnings = append(warnings, fmt.Sprintf(
			"total WASM memory budget (%d MiB) exceeds 40%% of available RAM (%d MiB)",
			totalWasm, hostRAMMB,
		))
	}
	return warnings
}
