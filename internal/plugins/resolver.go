// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"oblivion/internal/wasmplug"
)

const MaxPlanNodes = 16

var (
	ErrCycleDetected     = errors.New("dependency cycle detected")
	ErrMissingSource     = errors.New("third-party dependency requires explicit source")
	ErrDowngradeBlocked  = errors.New("version downgrade blocked (use --allow-downgrade in CLI)")
	ErrTOFUKeyMismatch   = errors.New("signing key changed from pinned TOFU key (use --trust-new-key in CLI)")
	ErrReverseDependency = errors.New("other installed plugins depend on this plugin")
)

// SemVer represents a parsed MAJOR.MINOR.PATCH version (optional pre-release suffix).
type SemVer struct {
	Major int
	Minor int
	Patch int
	Pre   string
}

// ParseSemVer parses "v1.2.3" or "1.2.3" (with optional "-pre" / "+build").
func ParseSemVer(s string) (SemVer, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var pre string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return SemVer{}, fmt.Errorf("invalid semver %q", s)
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return SemVer{}, fmt.Errorf("invalid semver major %q", s)
	}
	minV, err := strconv.Atoi(parts[1])
	if err != nil || minV < 0 {
		return SemVer{}, fmt.Errorf("invalid semver minor %q", s)
	}
	pat, err := strconv.Atoi(parts[2])
	if err != nil || pat < 0 {
		return SemVer{}, fmt.Errorf("invalid semver patch %q", s)
	}
	return SemVer{Major: maj, Minor: minV, Patch: pat, Pre: pre}, nil
}

// CompareSemVer returns -1, 0, or +1.
func CompareSemVer(a, b SemVer) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	// Release > pre-release.
	if a.Pre == b.Pre {
		return 0
	}
	if a.Pre == "" {
		return 1
	}
	if b.Pre == "" {
		return -1
	}
	if a.Pre < b.Pre {
		return -1
	}
	return 1
}

// MatchConstraint checks whether ver satisfies a constraint string such as
// ">=1.0.0 <2.0.0", "^1.2.0", "=0.1.0", or "" (any).
func MatchConstraint(verStr, constraint string) (bool, error) {
	constraint = strings.TrimSpace(constraint)
	if constraint == "" || constraint == "*" {
		_, err := ParseSemVer(verStr)
		return err == nil, err
	}
	v, err := ParseSemVer(verStr)
	if err != nil {
		return false, err
	}
	for _, tok := range strings.Fields(constraint) {
		ok, err := matchSingleConstraint(v, tok)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func matchSingleConstraint(v SemVer, tok string) (bool, error) {
	switch {
	case strings.HasPrefix(tok, ">="):
		t, err := ParseSemVer(tok[2:])
		return err == nil && CompareSemVer(v, t) >= 0, err
	case strings.HasPrefix(tok, "<="):
		t, err := ParseSemVer(tok[2:])
		return err == nil && CompareSemVer(v, t) <= 0, err
	case strings.HasPrefix(tok, ">"):
		t, err := ParseSemVer(tok[1:])
		return err == nil && CompareSemVer(v, t) > 0, err
	case strings.HasPrefix(tok, "<"):
		t, err := ParseSemVer(tok[1:])
		return err == nil && CompareSemVer(v, t) < 0, err
	case strings.HasPrefix(tok, "="):
		t, err := ParseSemVer(tok[1:])
		return err == nil && CompareSemVer(v, t) == 0, err
	case strings.HasPrefix(tok, "^"):
		t, err := ParseSemVer(tok[1:])
		if err != nil {
			return false, err
		}
		if CompareSemVer(v, t) < 0 {
			return false, nil
		}
		var upper SemVer
		switch {
		case t.Major > 0:
			upper = SemVer{Major: t.Major + 1}
		case t.Minor > 0:
			upper = SemVer{Minor: t.Minor + 1}
		default:
			upper = SemVer{Patch: t.Patch + 1}
		}
		return CompareSemVer(v, upper) < 0, nil
	default:
		t, err := ParseSemVer(tok)
		return err == nil && CompareSemVer(v, t) == 0, err
	}
}

// InstalledMeta describes an already installed (built-in or WASM) plugin for resolution.
type InstalledMeta struct {
	ID       string
	Version  string
	PubKey   string
	BuiltIn  bool
	Manifest wasmplug.Manifest
}

// CandidatePackage is a fetched/staged plugin candidate ready for DAG resolution.
type CandidatePackage struct {
	Manifest      wasmplug.Manifest
	Source        string
	PubKey        string
	Signed        bool
	ContentSHA256 string
}

// ResolveOptions configures safety policies during DAG resolution.
type ResolveOptions struct {
	AllowDowngrade bool
	TrustNewKey    bool
	HostRAMMB      int
	ExistingWasmMB int
}

// PlanNode is a single plugin to install/update in topological order.
type PlanNode struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	Source        string   `json:"source"`
	PubKey        string   `json:"pubkey,omitempty"`
	ContentSHA256 string   `json:"content_sha256"`
	Signed        bool     `json:"signed"`
	Capabilities  []string `json:"capabilities,omitempty"`
	MemoryMB      int      `json:"memory_mb"`
	Update        bool     `json:"update,omitempty"`
	PrevVersion   string   `json:"prev_version,omitempty"`
}

// ResolveResult holds the ordered nodes and advisory warnings of a resolved DAG.
type ResolveResult struct {
	Order       []PlanNode
	RAMWarnings []string
	Warnings    []string
}

// ResolveDAG validates dependencies, versions, TOFU keys, anti-downgrade, and
// resource budgets, returning nodes in topological install order (dependencies first).
func ResolveDAG(
	rootID string,
	candidates map[string]CandidatePackage,
	installed map[string]InstalledMeta,
	opts ResolveOptions,
) (*ResolveResult, error) {
	if len(candidates) > MaxPlanNodes {
		return nil, fmt.Errorf("plan exceeds maximum of %d plugins", MaxPlanNodes)
	}
	if _, ok := candidates[rootID]; !ok {
		return nil, fmt.Errorf("root plugin %q not found in candidates", rootID)
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(candidates))
	var order []PlanNode
	var ramWarnings []string
	var warnings []string
	accumRAM := opts.ExistingWasmMB

	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case visiting:
			return fmt.Errorf("%w involving %q", ErrCycleDetected, id)
		case visited:
			return nil
		}
		state[id] = visiting

		cand, ok := candidates[id]
		if !ok {
			return fmt.Errorf("plugin %q missing from candidates", id)
		}
		mf := cand.Manifest
		if mf.APIVersion != wasmplug.APIVersion {
			return fmt.Errorf("plugin %q requires api_version %d, host supports %d", mf.ID, mf.APIVersion, wasmplug.APIVersion)
		}
		if _, err := ParseSemVer(mf.Version); err != nil {
			return fmt.Errorf("plugin %q has invalid version %q: %w", mf.ID, mf.Version, err)
		}

		var prev InstalledMeta
		hasPrev := false
		if ex, ok := installed[id]; ok {
			if ex.BuiltIn {
				return fmt.Errorf("plugin %q collides with built-in plugin", id)
			}
			hasPrev = true
			prev = ex

			newV, _ := ParseSemVer(mf.Version)
			oldV, err := ParseSemVer(ex.Version)
			if err == nil && CompareSemVer(newV, oldV) < 0 && !opts.AllowDowngrade {
				return fmt.Errorf("%w: %s %s -> %s", ErrDowngradeBlocked, id, ex.Version, mf.Version)
			}
			if ex.PubKey != "" && cand.PubKey != ex.PubKey && !opts.TrustNewKey {
				return fmt.Errorf("%w for %q", ErrTOFUKeyMismatch, id)
			}
			if ex.PubKey != "" && cand.PubKey != ex.PubKey && opts.TrustNewKey {
				warnings = append(warnings, fmt.Sprintf("key rotation accepted for %q (--trust-new-key)", id))
			}
		}

		for _, dep := range mf.Requires {
			// Check if satisfied by an already installed plugin (built-in or WASM).
			if ex, ok := installed[dep.ID]; ok {
				match, err := MatchConstraint(ex.Version, dep.Version)
				if err != nil {
					return fmt.Errorf("plugin %q dependency %q constraint %q: %w", id, dep.ID, dep.Version, err)
				}
				if match {
					// If also in candidates (e.g., updating), visit it; otherwise already satisfied.
					if _, inCand := candidates[dep.ID]; !inCand {
						continue
					}
				} else if ex.BuiltIn {
					return fmt.Errorf("plugin %q requires built-in %q %s, installed is %s", id, dep.ID, dep.Version, ex.Version)
				}
			}

			// Not satisfied by built-in/installed: must have a candidate with explicit source for third-party.
			depCand, inCand := candidates[dep.ID]
			if !inCand {
				if strings.TrimSpace(dep.Source) == "" {
					return fmt.Errorf("%w: %q (required by %q)", ErrMissingSource, dep.ID, id)
				}
				return fmt.Errorf("dependency %q (%s) not fetched", dep.ID, dep.Source)
			}
			match, err := MatchConstraint(depCand.Manifest.Version, dep.Version)
			if err != nil {
				return fmt.Errorf("plugin %q dependency %q constraint %q: %w", id, dep.ID, dep.Version, err)
			}
			if !match {
				return fmt.Errorf("plugin %q requires %q %s, candidate is %s", id, dep.ID, dep.Version, depCand.Manifest.Version)
			}
			if err := visit(dep.ID); err != nil {
				return err
			}
		}

		state[id] = visited
		if !cand.Signed {
			warnings = append(warnings, fmt.Sprintf("plugin %q is UNSIGNED (offline install only)", id))
		}
		ramWarnings = append(ramWarnings, wasmplug.CheckResources(opts.HostRAMMB, accumRAM, mf)...)
		accumRAM += mf.EffectiveMemoryMB()

		node := PlanNode{
			ID:            mf.ID,
			Name:          mf.Name,
			Version:       mf.Version,
			Source:        cand.Source,
			PubKey:        cand.PubKey,
			ContentSHA256: cand.ContentSHA256,
			Signed:        cand.Signed,
			Capabilities:  slices.Clone(mf.Capabilities),
			MemoryMB:      mf.EffectiveMemoryMB(),
			Update:        hasPrev,
		}
		if hasPrev {
			node.PrevVersion = prev.Version
		}
		order = append(order, node)
		return nil
	}

	if err := visit(rootID); err != nil {
		return nil, err
	}
	return &ResolveResult{
		Order:       order,
		RAMWarnings: ramWarnings,
		Warnings:    warnings,
	}, nil
}

// CheckDependents returns the topological removal order for targetID (dependents
// first, targetID last). If other installed plugins depend on targetID and
// cascade is false, it returns ErrReverseDependency.
func CheckDependents(targetID string, installed map[string]InstalledMeta, cascade bool) ([]string, error) {
	rev := make(map[string][]string)
	for id, meta := range installed {
		if meta.BuiltIn {
			continue
		}
		for _, dep := range meta.Manifest.Requires {
			rev[dep.ID] = append(rev[dep.ID], id)
		}
	}
	for k := range rev {
		slices.Sort(rev[k])
	}

	if len(rev[targetID]) > 0 && !cascade {
		return nil, fmt.Errorf("%w: %s", ErrReverseDependency, strings.Join(rev[targetID], ", "))
	}

	var order []string
	seen := map[string]bool{}
	var dfs func(id string)
	dfs = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, depBy := range rev[id] {
			dfs(depBy)
		}
		order = append(order, id)
	}
	dfs(targetID)
	return order, nil
}
