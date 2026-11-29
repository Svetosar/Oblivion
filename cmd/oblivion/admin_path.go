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
	rotate := false
	switch len(args) {
	case 0:
	case 1:
		if args[0] != "--rotate" {
			return fmt.Errorf("usage: %s admin-path [--rotate]", brand.Slug)
		}
		rotate = true
	default:
		return fmt.Errorf("usage: %s admin-path [--rotate]", brand.Slug)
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
	}
	return nil
}
