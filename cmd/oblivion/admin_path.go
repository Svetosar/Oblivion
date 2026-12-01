// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"os"

	"oblivion/internal/admin"
	"oblivion/internal/brand"
	"oblivion/internal/config"
	"oblivion/internal/db"
)

func runAdminPath(cfg config.Config, args []string) error {
	args, yes := extractFlag(args, "--yes")
	args, rotate := extractFlag(args, "--rotate")
	if len(args) != 0 {
		return fmt.Errorf("usage: %s admin-path [--rotate] [--yes]", brand.Slug)
	}
	if rotate {
		if err := confirmDanger(os.Stdin, os.Stderr, isTerminalFile(os.Stdin),
			"rotating the admin path invalidates the current admin URL after restart",
			"yes", yes); err != nil {
			return err
		}
	}
	if _, err := os.Stat(cfg.DBPath()); err != nil {
		return fmt.Errorf("no database in %s: start the server first", cfg.DataDir)
	}
	ctx := context.Background()
	d, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer d.Close()

	var prefix string
	if rotate {
		prefix, err = admin.RotatePrefix(ctx, d)
	} else {
		prefix, err = admin.EnsurePrefix(ctx, d)
	}
	if err != nil {
		return err
	}
	fmt.Println(admin.MountPath(prefix))
	if rotate {
		fmt.Fprintln(os.Stderr, "(takes effect after restart)")
		logBreakGlass(os.Stderr, "admin_path.rotate", "admin")
	}
	return nil
}
