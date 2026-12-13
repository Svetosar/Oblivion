// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"oblivion/internal/brand"
	"oblivion/internal/config"
	"oblivion/internal/db"
	"oblivion/internal/plugins"
	"oblivion/plugins/auth"
)

const userUsage = `usage:
  %[1]s user list
  %[1]s user create <login> <admin|editor|author> [--generate]
  %[1]s user reset-password <login> [--generate] [--yes]
  %[1]s user revoke-sessions <login | --all> [--yes]
  %[1]s user disable <login> [--yes]
  %[1]s user enable <login>`

// runUser manages accounts in the data directory. Passwords are read
// interactively without echo in a TTY, piped via stdin, or generated with
// --generate (never passed as CLI arguments).
func runUser(cfg config.Config, args []string) error {
	usage := fmt.Errorf(userUsage, brand.Slug)
	if len(args) == 0 {
		return usage
	}
	cmd, rest := args[0], args[1:]
	rest, yes := extractFlag(rest, "--yes")
	rest, gen := extractFlag(rest, "--generate")

	want := map[string]int{
		"list":            0,
		"create":          2,
		"reset-password":  1,
		"revoke-sessions": 1,
		"disable":         1,
		"enable":          1,
	}
	n, known := want[cmd]
	if !known || len(rest) != n {
		return usage
	}
	if gen && cmd != "create" && cmd != "reset-password" {
		return usage
	}

	isTTY := isTerminalFile(os.Stdin)
	switch cmd {
	case "reset-password":
		if err := confirmDanger(os.Stdin, os.Stderr, isTTY,
			fmt.Sprintf("this resets the password of %q and ends all their sessions", rest[0]),
			rest[0], yes); err != nil {
			return err
		}
	case "disable":
		if err := confirmDanger(os.Stdin, os.Stderr, isTTY,
			fmt.Sprintf("this disables %q and ends all their sessions", rest[0]),
			"yes", yes); err != nil {
			return err
		}
	case "revoke-sessions":
		if rest[0] == "--all" {
			if err := confirmDanger(os.Stdin, os.Stderr, isTTY,
				"this ends ALL active sessions for EVERY user",
				"ALL", yes); err != nil {
				return err
			}
		} else {
			if err := confirmDanger(os.Stdin, os.Stderr, isTTY,
				fmt.Sprintf("this ends all active sessions of %q", rest[0]),
				rest[0], yes); err != nil {
				return err
			}
		}
	}

	var password string
	if cmd == "create" || cmd == "reset-password" {
		var err error
		if gen {
			password, err = generatePassword()
		} else {
			password, err = readPasswordInteractive(os.Stdin, os.Stderr, rest[0])
		}
		if err != nil {
			return err
		}
	}

	ctx := context.Background()
	if cmd != "create" {
		if _, err := os.Stat(cfg.DBPath()); err != nil {
			if cmd == "list" {
				return nil // a volume that was never used has no accounts; do not create a database for that
			}
			return fmt.Errorf("no database in %s: nothing to manage yet", cfg.DataDir)
		}
	}
	d, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer d.Close()
	// On a fresh volume the server has not created the accounts schema yet.
	if err := plugins.MigratePlugin(ctx, d, auth.New()); err != nil {
		return err
	}
	a := auth.NewAdmin(d)

	switch cmd {
	case "list":
		users, err := a.List(ctx)
		if err != nil {
			return err
		}
		for _, u := range users {
			state := "active"
			if u.Disabled {
				state = "disabled"
			}
			fmt.Printf("%d\t%s\t%s\t%s\t%s\n", u.ID, u.Username, u.Role, state, time.Unix(u.CreatedAt, 0).UTC().Format(time.RFC3339))
		}
		return nil
	case "create":
		err = a.Create(ctx, rest[0], password, rest[1])
	case "reset-password":
		err = a.ResetPassword(ctx, rest[0], password)
	case "disable":
		err = a.SetDisabled(ctx, rest[0], true)
	case "enable":
		err = a.SetDisabled(ctx, rest[0], false)
	case "revoke-sessions":
		var count int64
		if rest[0] == "--all" {
			count, err = a.RevokeAllSessions(ctx)
			if err == nil {
				fmt.Printf("ended %d active session(s) for all users\n", count)
				logBreakGlass(os.Stderr, "user.revoke_sessions", "all")
			}
			return err
		}
		count, err = a.RevokeSessions(ctx, rest[0])
		if err == nil {
			fmt.Printf("ended %d active session(s) for %s\n", count, rest[0])
			logBreakGlass(os.Stderr, "user.revoke_sessions", rest[0])
		}
		return err
	}
	if err != nil {
		return err
	}
	switch cmd {
	case "create":
		fmt.Printf("user %s created\n", rest[0])
		if gen {
			fmt.Printf("generated password for %s: %s\n(save it now; it will not be shown again)\n", rest[0], password)
		}
		logBreakGlass(os.Stderr, "user.create", rest[0])
	case "reset-password":
		fmt.Printf("password of %s changed; its sessions were ended\n", rest[0])
		if gen {
			fmt.Printf("generated password for %s: %s\n(save it now; it will not be shown again)\n", rest[0], password)
		}
		logBreakGlass(os.Stderr, "user.reset_password", rest[0])
	case "disable":
		fmt.Printf("%s disabled; its sessions were ended\n", rest[0])
		logBreakGlass(os.Stderr, "user.disable", rest[0])
	case "enable":
		fmt.Printf("%s enabled\n", rest[0])
		logBreakGlass(os.Stderr, "user.enable", rest[0])
	}
	return nil
}
