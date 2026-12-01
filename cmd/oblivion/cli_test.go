// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"oblivion/internal/config"
	"oblivion/internal/db"
	"oblivion/internal/plugins"
	"oblivion/plugins/auth"
)

func TestConfirmDanger(t *testing.T) {
	var errw bytes.Buffer

	// Non-TTY fails closed without --yes.
	if err := confirmDanger(strings.NewReader(""), &errw, false, "wipe", "yes", false); err == nil {
		t.Fatal("expected error in non-TTY without --yes")
	}
	// Non-TTY succeeds with --yes.
	if err := confirmDanger(strings.NewReader(""), &errw, false, "wipe", "yes", true); err != nil {
		t.Fatalf("unexpected error with --yes: %v", err)
	}

	// TTY rejects mismatched token.
	errw.Reset()
	if err := confirmDanger(strings.NewReader("nope\n"), &errw, true, "reset", "alice", false); err == nil {
		t.Fatal("expected error on mismatched confirmation token")
	}
	// TTY accepts exact token.
	errw.Reset()
	if err := confirmDanger(strings.NewReader("alice\n"), &errw, true, "reset", "alice", false); err != nil {
		t.Fatalf("expected exact token to pass: %v", err)
	}
}

func TestGeneratePassword(t *testing.T) {
	p1, err := generatePassword()
	if err != nil {
		t.Fatal(err)
	}
	p2, err := generatePassword()
	if err != nil {
		t.Fatal(err)
	}
	if len(p1) != 20 || len(p2) != 20 {
		t.Fatalf("unexpected lengths: %d, %d", len(p1), len(p2))
	}
	if p1 == p2 {
		t.Fatal("two generated passwords collided")
	}
	for i := 0; i < len(p1); i++ {
		if p1[i] < 0x21 || p1[i] > 0x7e {
			t.Fatalf("non-printable ASCII byte %x in generated password", p1[i])
		}
	}
}

func TestDoctorTo(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir}
	ctx := context.Background()

	d, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := plugins.MigratePlugin(ctx, d, auth.New()); err != nil {
		t.Fatal(err)
	}
	adm := auth.NewAdmin(d)
	if err := adm.Create(ctx, "alice", "correct horse battery!", "admin"); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()

	var out bytes.Buffer
	if err := doctorTo(ctx, cfg, &out, false); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "database:   ok") {
		t.Fatalf("expected database ok in doctor output:\n%s", s)
	}
	if !strings.Contains(s, "users:      1 (1 active admin)") {
		t.Fatalf("expected 1 active admin in doctor output:\n%s", s)
	}
	if !strings.Contains(s, "/<32-char>/admin/") {
		t.Fatalf("expected masked admin-path by default:\n%s", s)
	}

	out.Reset()
	if err := doctorTo(ctx, cfg, &out, true); err != nil {
		t.Fatal(err)
	}
	s2 := out.String()
	if strings.Contains(s2, "/<32-char>/admin/") || !strings.Contains(s2, "/admin/") {
		t.Fatalf("expected revealed admin-path with showAdminPath=true:\n%s", s2)
	}
}
