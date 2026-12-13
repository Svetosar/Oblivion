// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins

import (
	"errors"
	"slices"
	"testing"

	"oblivion/internal/wasmplug"
)

func TestSemVerAndConstraints(t *testing.T) {
	cases := []struct {
		ver  string
		c    string
		want bool
	}{
		{"1.2.3", ">=1.0.0 <2.0.0", true},
		{"2.0.0", ">=1.0.0 <2.0.0", false},
		{"1.5.0", "^1.2.0", true},
		{"2.0.0", "^1.2.0", false},
		{"0.2.5", "^0.2.0", true},
		{"0.3.0", "^0.2.0", false},
		{"1.0.0", "=1.0.0", true},
		{"1.0.0-alpha.1", ">=1.0.0", false},
	}
	for _, tc := range cases {
		got, err := MatchConstraint(tc.ver, tc.c)
		if err != nil {
			t.Fatalf("MatchConstraint(%q, %q): %v", tc.ver, tc.c, err)
		}
		if got != tc.want {
			t.Fatalf("MatchConstraint(%q, %q) = %v, want %v", tc.ver, tc.c, got, tc.want)
		}
	}
}

func TestResolveDAGSuccessAndOrder(t *testing.T) {
	installed := map[string]InstalledMeta{
		"content": {ID: "content", Version: "0.1.0", BuiltIn: true},
	}
	cands := map[string]CandidatePackage{
		"comments": {
			Source: "owner/comments",
			PubKey: "aa",
			Signed: true,
			Manifest: wasmplug.Manifest{
				ID: "comments", Name: "Comments", Version: "1.0.0", APIVersion: 1,
				Requires: []wasmplug.Dependency{
					{ID: "content", Version: ">=0.1.0"},
					{ID: "core", Version: "^1.0.0", Source: "owner/core"},
				},
			},
		},
		"core": {
			Source: "owner/core",
			PubKey: "bb",
			Signed: true,
			Manifest: wasmplug.Manifest{
				ID: "core", Name: "Core", Version: "1.2.0", APIVersion: 1,
			},
		},
	}
	res, err := ResolveDAG("comments", cands, installed, ResolveOptions{HostRAMMB: 512})
	if err != nil {
		t.Fatalf("ResolveDAG: %v", err)
	}
	if len(res.Order) != 2 || res.Order[0].ID != "core" || res.Order[1].ID != "comments" {
		t.Fatalf("unexpected topological order: %+v", res.Order)
	}
}

func TestResolveDAGSecurityChecks(t *testing.T) {
	t.Run("cycle", func(t *testing.T) {
		cands := map[string]CandidatePackage{
			"a": {Manifest: wasmplug.Manifest{ID: "a", Name: "A", Version: "1.0.0", APIVersion: 1, Requires: []wasmplug.Dependency{{ID: "b", Source: "x/b"}}}},
			"b": {Manifest: wasmplug.Manifest{ID: "b", Name: "B", Version: "1.0.0", APIVersion: 1, Requires: []wasmplug.Dependency{{ID: "a", Source: "x/a"}}}},
		}
		if _, err := ResolveDAG("a", cands, nil, ResolveOptions{}); !errors.Is(err, ErrCycleDetected) {
			t.Fatalf("want ErrCycleDetected, got %v", err)
		}
	})

	t.Run("missing_source", func(t *testing.T) {
		cands := map[string]CandidatePackage{
			"a": {Manifest: wasmplug.Manifest{ID: "a", Name: "A", Version: "1.0.0", APIVersion: 1, Requires: []wasmplug.Dependency{{ID: "b"}}}},
		}
		if _, err := ResolveDAG("a", cands, nil, ResolveOptions{}); !errors.Is(err, ErrMissingSource) {
			t.Fatalf("want ErrMissingSource, got %v", err)
		}
	})

	t.Run("downgrade_blocked", func(t *testing.T) {
		installed := map[string]InstalledMeta{
			"a": {ID: "a", Version: "2.0.0", PubKey: "aa"},
		}
		cands := map[string]CandidatePackage{
			"a": {PubKey: "aa", Signed: true, Manifest: wasmplug.Manifest{ID: "a", Name: "A", Version: "1.9.0", APIVersion: 1}},
		}
		if _, err := ResolveDAG("a", cands, installed, ResolveOptions{}); !errors.Is(err, ErrDowngradeBlocked) {
			t.Fatalf("want ErrDowngradeBlocked, got %v", err)
		}
		if _, err := ResolveDAG("a", cands, installed, ResolveOptions{AllowDowngrade: true}); err != nil {
			t.Fatalf("expected AllowDowngrade to succeed, got %v", err)
		}
	})

	t.Run("tofu_key_mismatch", func(t *testing.T) {
		installed := map[string]InstalledMeta{
			"a": {ID: "a", Version: "1.0.0", PubKey: "aa"},
		}
		cands := map[string]CandidatePackage{
			"a": {PubKey: "bb", Signed: true, Manifest: wasmplug.Manifest{ID: "a", Name: "A", Version: "1.1.0", APIVersion: 1}},
		}
		if _, err := ResolveDAG("a", cands, installed, ResolveOptions{}); !errors.Is(err, ErrTOFUKeyMismatch) {
			t.Fatalf("want ErrTOFUKeyMismatch, got %v", err)
		}
		if _, err := ResolveDAG("a", cands, installed, ResolveOptions{TrustNewKey: true}); err != nil {
			t.Fatalf("expected TrustNewKey to succeed, got %v", err)
		}
	})

	t.Run("ram_warning", func(t *testing.T) {
		cands := map[string]CandidatePackage{
			"heavy": {Signed: true, PubKey: "aa", Manifest: wasmplug.Manifest{
				ID: "heavy", Name: "Heavy", Version: "1.0.0", APIVersion: 1,
				Resources: wasmplug.Resources{MemoryMB: 128, MinHostRAMMB: 1024},
			}},
		}
		res, err := ResolveDAG("heavy", cands, nil, ResolveOptions{HostRAMMB: 512})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.RAMWarnings) == 0 {
			t.Fatal("expected OOM RAM warning")
		}
	})
}

func TestCheckDependents(t *testing.T) {
	installed := map[string]InstalledMeta{
		"core":     {ID: "core", Version: "1.0.0"},
		"comments": {ID: "comments", Version: "1.0.0", Manifest: wasmplug.Manifest{Requires: []wasmplug.Dependency{{ID: "core"}}}},
	}
	if _, err := CheckDependents("core", installed, false); !errors.Is(err, ErrReverseDependency) {
		t.Fatalf("want ErrReverseDependency, got %v", err)
	}
	order, err := CheckDependents("core", installed, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, []string{"comments", "core"}) {
		t.Fatalf("unexpected cascade order: %v", order)
	}
}
