// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"

	"oblivion/internal/brand"
	"oblivion/internal/config"
	"oblivion/internal/db"
	"oblivion/internal/plugins"
	officialplugins "oblivion/plugins"
)

const pluginUsage = `usage:
  %[1]s plugin list
  %[1]s plugin enable <id>
  %[1]s plugin disable <id> [--yes]`

// runPlugin lists or toggles compiled-in plugins in the data directory.
func runPlugin(cfg config.Config, args []string) error {
	usage := fmt.Errorf(pluginUsage, brand.Slug)
	if len(args) == 0 {
		return usage
	}
	cmd, rest := args[0], args[1:]
	rest, yes := extractFlag(rest, "--yes")
	want := map[string]int{"list": 0, "enable": 1, "disable": 1}
	n, ok := want[cmd]
	if !ok || len(rest) != n {
		return usage
	}
	if cmd == "disable" {
		if err := confirmDanger(os.Stdin, os.Stderr, isTerminalFile(os.Stdin),
			fmt.Sprintf("disabling plugin %q takes effect after restart", rest[0]),
			"yes", yes); err != nil {
			return err
		}
	}
	if _, err := os.Stat(cfg.DBPath()); err != nil {
		return fmt.Errorf("no database in %s: nothing to manage yet", cfg.DataDir)
	}
	ctx := context.Background()
	d, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer d.Close()

	mgr := plugins.New(slog.New(slog.NewTextHandler(io.Discard, nil)), d, officialplugins.EssentialIDs...)
	for _, p := range officialplugins.All() {
		mgr.Register(p)
	}

	switch cmd {
	case "list":
		items, err := mgr.List(ctx)
		if err != nil {
			return err
		}
		for _, p := range items {
			state := "enabled"
			if !p.Enabled {
				state = "disabled"
			}
			kind := "optional"
			if p.Essential {
				kind = "essential"
			}
			fmt.Printf("%s\t%s\t%s\t%s\t%s\n", p.ID, state, kind, p.Name, p.Version)
		}
		return nil
	case "enable", "disable":
		enable := cmd == "enable"
		if _, err := mgr.SetEnabled(ctx, rest[0], enable); err != nil {
			return err
		}
		verb := "disabled"
		action := "plugin.disable"
		if enable {
			verb = "enabled"
			action = "plugin.enable"
		}
		fmt.Printf("plugin %s %s (takes effect after restart)\n", rest[0], verb)
		logBreakGlass(os.Stderr, action, rest[0])
		return nil
	}
	return usage
}
