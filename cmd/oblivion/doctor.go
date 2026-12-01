// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"oblivion/internal/admin"
	"oblivion/internal/brand"
	"oblivion/internal/config"
	"oblivion/internal/db"
	"oblivion/internal/plugins"
	officialplugins "oblivion/plugins"
)

func runDoctor(cfg config.Config, args []string) error {
	args, showAdminPath := extractFlag(args, "--show-admin-path")
	if len(args) != 0 {
		return fmt.Errorf("usage: %s doctor [--show-admin-path]", brand.Slug)
	}
	return doctorTo(context.Background(), cfg, os.Stdout, showAdminPath)
}

func doctorTo(ctx context.Context, cfg config.Config, out io.Writer, showAdminPath bool) error {
	if _, err := os.Stat(cfg.DBPath()); err != nil {
		return fmt.Errorf("no database in %s: start the server first", cfg.DataDir)
	}
	d, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer d.Close()

	var qc string
	if err := d.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&qc); err != nil {
		fmt.Fprintf(out, "database:   error (%v)\n", err)
	} else {
		fmt.Fprintf(out, "database:   %s\n", qc)
	}

	var totalUsers, activeAdmins int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN role='admin' AND disabled=0 THEN 1 ELSE 0 END), 0) FROM auth_users`).Scan(&totalUsers, &activeAdmins); err != nil {
		fmt.Fprintf(out, "users:      unavailable (%v)\n", err)
	} else {
		fmt.Fprintf(out, "users:      %d (%d active admin)\n", totalUsers, activeAdmins)
		if activeAdmins == 0 {
			fmt.Fprintln(out, "WARNING:    no active administrators (create one with `user create <login> admin`)")
		}
	}

	mgr := plugins.New(slog.New(slog.NewTextHandler(io.Discard, nil)), d, officialplugins.EssentialIDs...)
	for _, p := range officialplugins.All() {
		mgr.Register(p)
	}
	if items, err := mgr.List(ctx); err != nil {
		fmt.Fprintf(out, "plugins:    unavailable (%v)\n", err)
	} else {
		var enabled, disabled []string
		for _, p := range items {
			if p.Enabled {
				enabled = append(enabled, p.ID)
			} else {
				disabled = append(disabled, p.ID)
			}
		}
		fmt.Fprintf(out, "plugins:    enabled=[%s] disabled=[%s]\n", strings.Join(enabled, ", "), strings.Join(disabled, ", "))
	}

	if showAdminPath {
		prefix, err := admin.EnsurePrefix(ctx, d)
		if err != nil {
			fmt.Fprintf(out, "admin-path: error (%v)\n", err)
		} else {
			fmt.Fprintf(out, "admin-path: %s\n", admin.MountPath(prefix))
		}
	} else {
		fmt.Fprintln(out, "admin-path: /<32-char>/admin/ (pass --show-admin-path to reveal)")
	}
	return nil
}
