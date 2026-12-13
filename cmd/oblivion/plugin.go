// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"oblivion/internal/brand"
	"oblivion/internal/config"
	"oblivion/internal/db"
	"oblivion/internal/plugins"
	"oblivion/internal/wasmplug"
	"oblivion/internal/wpkg"
	officialplugins "oblivion/plugins"
)

const pluginUsage = `usage:
  %[1]s plugin list
  %[1]s plugin enable <id>
  %[1]s plugin disable <id> [--yes]
  %[1]s plugin keygen -o <keyfile> [--no-password]
  %[1]s plugin pack --manifest <path> --wasm <path> [--key <path>] [--no-compress] -o <out.wpkg>
  %[1]s plugin verify <file.wpkg> [--pubkey <hex>]
  %[1]s plugin inspect <file.wpkg>
  %[1]s plugin install <source|file.wpkg> [--trust-new-key] [--allow-downgrade] [--yes]
  %[1]s plugin update <id|all> [--trust-new-key] [--yes]
  %[1]s plugin remove <id> [--purge] [--cascade] [--yes]
  %[1]s plugin catalog <add <url> | list | refresh <id|all> | remove <id>> [--yes]`

// runPlugin dispatches plugin lifecycle and .wpkg packaging commands.
func runPlugin(cfg config.Config, args []string) error {
	usage := fmt.Errorf(pluginUsage, brand.Slug)
	if len(args) == 0 {
		return usage
	}
	cmd, rest := args[0], args[1:]

	switch cmd {
	case "keygen":
		return runPluginKeygen(rest)
	case "pack":
		return runPluginPack(rest)
	case "verify":
		return runPluginVerify(rest, false)
	case "inspect":
		return runPluginVerify(rest, true)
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
	mgr.SetDataDir(cfg.DataDir)
	mgr.SetPluginManagerConfig(cfg.PluginInstallFromAdmin, cfg.MaxPluginMB)
	for _, p := range officialplugins.All() {
		mgr.Register(p)
	}

	switch cmd {
	case "list":
		if len(rest) != 0 {
			return usage
		}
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
			} else if p.WASM {
				kind = "wasm"
			}
			fmt.Printf("%s\t%s\t%s\t%s\t%s\n", p.ID, state, kind, p.Name, p.Version)
		}
		return nil
	case "enable", "disable":
		rest, yes := extractFlag(rest, "--yes")
		if len(rest) != 1 {
			return usage
		}
		if cmd == "disable" {
			if err := confirmDanger(os.Stdin, os.Stderr, isTerminalFile(os.Stdin),
				fmt.Sprintf("disabling plugin %q", rest[0]), "yes", yes); err != nil {
				return err
			}
		}
		enable := cmd == "enable"
		if _, err := mgr.SetEnabled(ctx, rest[0], enable); err != nil {
			return err
		}
		verb, action := "disabled", "plugin.disable"
		if enable {
			verb, action = "enabled", "plugin.enable"
		}
		fmt.Printf("plugin %s %s\n", rest[0], verb)
		logBreakGlass(os.Stderr, action, rest[0])
		return nil
	case "install":
		return runPluginInstall(ctx, mgr, rest)
	case "update":
		return runPluginUpdate(ctx, mgr, rest)
	case "remove":
		return runPluginRemove(ctx, mgr, rest)
	case "catalog":
		return runPluginCatalog(ctx, mgr, rest)
	default:
		return usage
	}
}

func runPluginKeygen(args []string) error {
	fs := flag.NewFlagSet("plugin keygen", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	outPath := fs.String("o", "", "output key file")
	noPass := fs.Bool("no-password", false, "write unencrypted key (for CI/CD)")
	if err := fs.Parse(args); err != nil || *outPath == "" || fs.NArg() != 0 {
		return fmt.Errorf("usage: %s plugin keygen -o <keyfile> [--no-password]", brand.Slug)
	}
	var pass []byte
	if !*noPass {
		if envPass := os.Getenv("WPKG_KEY_PASSPHRASE"); envPass != "" {
			pass = []byte(envPass)
		} else {
			p, err := readPasswordInteractive(os.Stdin, os.Stderr, "signing key")
			if err != nil {
				return err
			}
			if p == "" {
				return errors.New("empty passphrase (use --no-password for unencrypted key)")
			}
			pass = []byte(p)
		}
	}
	pub, priv, err := wpkg.GenerateKey()
	if err != nil {
		return err
	}
	data, err := wpkg.MarshalPrivateKey(priv, pass)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*outPath, data, 0o600); err != nil {
		return err
	}
	fmt.Printf("key written to %s\npubkey: %s\n", *outPath, hex.EncodeToString(pub))
	return nil
}

func runPluginPack(args []string) error {
	fs := flag.NewFlagSet("plugin pack", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	mfPath := fs.String("manifest", "", "path to manifest.json")
	wasmPath := fs.String("wasm", "", "path to plugin.wasm")
	keyPath := fs.String("key", "", "path to ed25519 keyfile (optional)")
	noCompress := fs.Bool("no-compress", false, "disable gzip compression")
	outPath := fs.String("o", "", "output .wpkg path")
	if err := fs.Parse(args); err != nil || *mfPath == "" || *wasmPath == "" || *outPath == "" || fs.NArg() != 0 {
		return fmt.Errorf("usage: %s plugin pack --manifest <path> --wasm <path> [--key <path>] [--no-compress] -o <out.wpkg>", brand.Slug)
	}
	mfRaw, err := os.ReadFile(*mfPath)
	if err != nil {
		return err
	}
	if _, err := wasmplug.ParseManifest(mfRaw); err != nil {
		return err
	}
	wasmRaw, err := os.ReadFile(*wasmPath)
	if err != nil {
		return err
	}
	var priv ed25519.PrivateKey
	if *keyPath != "" {
		kRaw, err := os.ReadFile(*keyPath)
		if err != nil {
			return err
		}
		var pass []byte
		if envPass := os.Getenv("WPKG_KEY_PASSPHRASE"); envPass != "" {
			pass = []byte(envPass)
		} else if bytes.Contains(kRaw, []byte(`"encrypted": true`)) {
			p, err := readPasswordInteractive(os.Stdin, os.Stderr, "signing key")
			if err != nil {
				return err
			}
			pass = []byte(p)
		}
		priv, err = wpkg.UnmarshalPrivateKey(kRaw, pass)
		if err != nil {
			return err
		}
	}
	var out bytes.Buffer
	if err := wpkg.Pack(&out, mfRaw, wasmRaw, priv, !*noCompress); err != nil {
		return err
	}
	if err := os.WriteFile(*outPath, out.Bytes(), 0o600); err != nil {
		return err
	}
	fmt.Printf("packed %s (%d bytes, signed=%v)\n", *outPath, out.Len(), priv != nil)
	return nil
}

func runPluginVerify(args []string, inspect bool) error {
	fs := flag.NewFlagSet("plugin verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	wantPub := fs.String("pubkey", "", "expected hex ed25519 public key")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		return fmt.Errorf("usage: %s plugin verify <file.wpkg> [--pubkey <hex>]", brand.Slug)
	}
	f, err := os.Open(fs.Arg(0))
	if err != nil {
		return err
	}
	defer f.Close()

	pkg, err := wpkg.Open(f, wpkg.OpenOptions{RequireSignature: *wantPub != ""})
	if err != nil {
		return err
	}
	if *wantPub != "" && !strings.EqualFold(pkg.PubKeyHex, strings.TrimSpace(*wantPub)) {
		return fmt.Errorf("pubkey mismatch: got %s, want %s", pkg.PubKeyHex, *wantPub)
	}
	mf, err := wasmplug.ParseManifest(pkg.ManifestRaw)
	if err != nil {
		return err
	}
	fmt.Printf("id:             %s\nname:           %s\nversion:        %s\napi_version:    %d\nsigned:         %v\n",
		mf.ID, mf.Name, mf.Version, mf.APIVersion, pkg.Signed)
	if pkg.PubKeyHex != "" {
		fmt.Printf("pubkey:         %s\n", pkg.PubKeyHex)
	}
	fmt.Printf("content_sha256: %s\nwasm_bytes:     %d\n", pkg.ContentSHA256, len(pkg.WASM))
	if inspect {
		fmt.Printf("capabilities:   %v\nhooks:          %v\nrequires:       %d\n",
			mf.Capabilities, mf.Hooks, len(mf.Requires))
	}
	return nil
}

func runPluginInstall(ctx context.Context, mgr *plugins.Manager, args []string) error {
	rest, yes := extractFlag(args, "--yes")
	rest, trustNewKey := extractFlag(rest, "--trust-new-key")
	rest, allowDowngrade := extractFlag(rest, "--allow-downgrade")
	if len(rest) != 1 {
		return fmt.Errorf("usage: %s plugin install <source|file.wpkg> [--trust-new-key] [--allow-downgrade] [--yes]", brand.Slug)
	}
	target := rest[0]
	opts := plugins.ResolveOptions{AllowDowngrade: allowDowngrade, TrustNewKey: trustNewKey}

	var plan *plugins.InstallPlan
	var err error
	if st, statErr := os.Stat(target); statErr == nil && !st.IsDir() {
		f, err := os.Open(target)
		if err != nil {
			return err
		}
		defer f.Close()
		plan, err = mgr.PlanOffline(ctx, 0, f, opts)
		if err != nil {
			return err
		}
	} else {
		plan, err = mgr.PlanRemote(ctx, 0, target, opts)
		if err != nil {
			return err
		}
	}

	for _, n := range plan.Nodes {
		fmt.Printf("plan: %s@%s (source=%s signed=%v ram=%dMiB)\n", n.ID, n.Version, n.Source, n.Signed, n.MemoryMB)
	}
	for _, w := range append(plan.Warnings, plan.RAMWarnings...) {
		fmt.Fprintf(os.Stderr, "WARNING: %s\n", w)
	}
	if err := confirmDanger(os.Stdin, os.Stderr, isTerminalFile(os.Stdin),
		fmt.Sprintf("installing plugin %q", plan.RootID), "yes", yes); err != nil {
		return err
	}
	nodes, err := mgr.CommitPlan(ctx, 0, plan.PlanID)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		fmt.Printf("installed %s@%s\n", n.ID, n.Version)
		logBreakGlass(os.Stderr, "plugin.install", n.ID+"@"+n.Version)
	}
	return nil
}

func runPluginUpdate(ctx context.Context, mgr *plugins.Manager, args []string) error {
	rest, yes := extractFlag(args, "--yes")
	rest, trustNewKey := extractFlag(rest, "--trust-new-key")
	if len(rest) != 1 {
		return fmt.Errorf("usage: %s plugin update <id|all> [--trust-new-key] [--yes]", brand.Slug)
	}
	target := rest[0]
	installed, err := mgr.ListInstalledWASM(ctx)
	if err != nil {
		return err
	}
	var toUpdate []plugins.PlanNode
	for _, n := range installed {
		if target == "all" || n.ID == target {
			if n.Source == "" || n.Source == "offline" {
				if target != "all" {
					return fmt.Errorf("plugin %q was installed offline and has no remote source", n.ID)
				}
				continue
			}
			toUpdate = append(toUpdate, n)
		}
	}
	if len(toUpdate) == 0 {
		return fmt.Errorf("no updatable remote plugin matching %q", target)
	}
	for _, item := range toUpdate {
		plan, err := mgr.PlanRemote(ctx, 0, item.Source, plugins.ResolveOptions{TrustNewKey: trustNewKey})
		if err != nil {
			return err
		}
		if err := confirmDanger(os.Stdin, os.Stderr, isTerminalFile(os.Stdin),
			fmt.Sprintf("updating plugin %q", item.ID), "yes", yes); err != nil {
			return err
		}
		if _, err := mgr.CommitPlan(ctx, 0, plan.PlanID); err != nil {
			return err
		}
		fmt.Printf("updated %s\n", item.ID)
		logBreakGlass(os.Stderr, "plugin.update", item.ID)
	}
	return nil
}

func runPluginRemove(ctx context.Context, mgr *plugins.Manager, args []string) error {
	rest, yes := extractFlag(args, "--yes")
	rest, purge := extractFlag(rest, "--purge")
	rest, cascade := extractFlag(rest, "--cascade")
	if len(rest) != 1 {
		return fmt.Errorf("usage: %s plugin remove <id> [--purge] [--cascade] [--yes]", brand.Slug)
	}
	id := rest[0]
	if err := confirmDanger(os.Stdin, os.Stderr, isTerminalFile(os.Stdin),
		fmt.Sprintf("removing plugin %q (purge=%v, cascade=%v)", id, purge, cascade), id, yes); err != nil {
		return err
	}
	removed, err := mgr.RemovePlugin(ctx, id, purge, cascade)
	if err != nil {
		return err
	}
	fmt.Printf("removed: %s\n", strings.Join(removed, ", "))
	logBreakGlass(os.Stderr, "plugin.remove", strings.Join(removed, ","))
	return nil
}

func runPluginCatalog(ctx context.Context, mgr *plugins.Manager, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: %s plugin catalog <add <url> | list | refresh <id|all> | remove <id>> [--yes]", brand.Slug)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		cats, err := mgr.ListCatalogs(ctx)
		if err != nil {
			return err
		}
		for _, c := range cats {
			fmt.Printf("%s\tserial=%d\texpired=%v\tplugins=%d\t%s\n", c.ID, c.Serial, c.Expired, len(c.Plugins), c.URL)
		}
		return nil
	case "add":
		if len(rest) != 1 {
			return fmt.Errorf("usage: %s plugin catalog add <url>", brand.Slug)
		}
		ci, err := mgr.AddCatalog(ctx, rest[0])
		if err != nil {
			return err
		}
		fmt.Printf("catalog %s added (%d plugins, serial=%d)\n", ci.ID, len(ci.Plugins), ci.Serial)
		return nil
	case "refresh":
		if len(rest) != 1 {
			return fmt.Errorf("usage: %s plugin catalog refresh <id|all>", brand.Slug)
		}
		if rest[0] == "all" {
			cats, err := mgr.ListCatalogs(ctx)
			if err != nil {
				return err
			}
			for _, c := range cats {
				if _, err := mgr.RefreshCatalog(ctx, c.ID); err != nil {
					return err
				}
				fmt.Printf("refreshed %s\n", c.ID)
			}
			return nil
		}
		ci, err := mgr.RefreshCatalog(ctx, rest[0])
		if err != nil {
			return err
		}
		fmt.Printf("refreshed %s (serial=%d)\n", ci.ID, ci.Serial)
		return nil
	case "remove":
		rest, yes := extractFlag(rest, "--yes")
		if len(rest) != 1 {
			return fmt.Errorf("usage: %s plugin catalog remove <id> [--yes]", brand.Slug)
		}
		if err := confirmDanger(os.Stdin, os.Stderr, isTerminalFile(os.Stdin),
			fmt.Sprintf("removing catalog %q", rest[0]), "yes", yes); err != nil {
			return err
		}
		return mgr.RemoveCatalog(ctx, rest[0])
	default:
		return fmt.Errorf("unknown catalog command %q", sub)
	}
}
