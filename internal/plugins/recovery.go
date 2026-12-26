// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// writeFileDurable creates path with mode 0600, writes data, and fsyncs both
// the file and its parent directory so a crash after DB commit cannot lose it.
func writeFileDurable(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

// versionedDir creates a unique versioned directory under <pDir>/<id>/v-<sha16>
// (adding a random suffix if that directory already exists).
func versionedDir(pDir, id, sha string) (absDir, relPath string, err error) {
	short := sha
	if len(short) > 16 {
		short = short[:16]
	}
	if short == "" {
		short = "pkg"
	}
	pluginRoot := filepath.Join(pDir, id)
	if err := os.MkdirAll(pluginRoot, 0o700); err != nil {
		return "", "", err
	}
	name := "v-" + short
	candidate := filepath.Join(pluginRoot, name)
	if err := os.Mkdir(candidate, 0o700); err != nil {
		if !os.IsExist(err) {
			return "", "", err
		}
		suffix, rerr := randomHex(4)
		if rerr != nil {
			return "", "", rerr
		}
		name = "v-" + short + "-" + suffix
		candidate = filepath.Join(pluginRoot, name)
		if err := os.Mkdir(candidate, 0o700); err != nil {
			return "", "", err
		}
	}
	return candidate, filepath.Join(id, name, "plugin.wpkg"), nil
}

// reconcileWASMDirs removes orphaned versioned plugin directories (left behind
// by a crash before DB commit or after DB commit before cleanup) and legacy
// .new/.old temp directories. Only directories referenced by installed_plugins
// are kept.
func (m *Manager) reconcileWASMDirs(ctx context.Context) {
	pDir := m.pluginsDir()
	if pDir == "" {
		return
	}
	rows, err := m.db.QueryContext(ctx, `SELECT id, wpkg_path FROM installed_plugins`)
	if err != nil {
		m.log.Warn("reconcile wasm dirs: query installed_plugins", "err", err)
		return
	}
	activeDirs := make(map[string]bool)
	installedIDs := make(map[string]bool)
	for rows.Next() {
		var id, rel string
		if err := rows.Scan(&id, &rel); err == nil {
			installedIDs[id] = true
			clean := filepath.Clean(filepath.Join(pDir, rel))
			activeDirs[filepath.Dir(clean)] = true
		}
	}
	_ = rows.Close()

	entries, err := os.ReadDir(pDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".new") || strings.HasSuffix(name, ".old") {
			_ = os.RemoveAll(filepath.Join(pDir, name))
			continue
		}
		if !installedIDs[name] {
			continue
		}
		pluginDir := filepath.Join(pDir, name)
		subEntries, err := os.ReadDir(pluginDir)
		if err != nil {
			continue
		}
		for _, sub := range subEntries {
			if !sub.IsDir() || !strings.HasPrefix(sub.Name(), "v-") {
				continue
			}
			full := filepath.Join(pluginDir, sub.Name())
			if !activeDirs[full] {
				if err := os.RemoveAll(full); err != nil {
					m.log.Warn("reconcile wasm dirs: remove orphan", "path", full, "err", err)
				}
			}
		}
	}
}
