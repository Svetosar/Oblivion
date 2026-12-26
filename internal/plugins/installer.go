// SPDX-License-Identifier: AGPL-3.0-or-later

package plugins

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"oblivion/internal/wasmplug"
	"oblivion/internal/wpkg"
)

const (
	stagingTTL     = 10 * time.Minute
	maxActivePlans = 4
	httpTimeout    = 30 * time.Second
	maxRedirects   = 3
	wpkgUserAgent  = "wpkg-client/1"
)

var (
	ErrInstallDisabled = errors.New("plugin installation from admin UI is disabled")
	ErrPlanNotFound    = errors.New("install plan not found or expired")
	ErrSSRFBlocked     = errors.New("blocked private or non-HTTPS address")
	ErrCatalogExpired  = wpkg.ErrCatalogExpired
)

// InstallPlan is returned by PlanRemote / PlanOffline and committed by CommitPlan.
type InstallPlan struct {
	PlanID      string     `json:"plan_id"`
	RootID      string     `json:"root_id"`
	Nodes       []PlanNode `json:"nodes"`
	Warnings    []string   `json:"warnings,omitempty"`
	RAMWarnings []string   `json:"ram_warnings,omitempty"`
	ExpiresAt   time.Time  `json:"expires_at"`
}

type stagedPlan struct {
	ID        string
	UserID    int64
	RootID    string
	Nodes     []PlanNode
	Dir       string
	ExpiresAt time.Time
	AllowDown bool
	TrustKey  bool
}

// CatalogInfo describes a subscribed community catalog.
type CatalogInfo struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	URL       string               `json:"url"`
	PubKey    string               `json:"pubkey"`
	Serial    uint64               `json:"serial"`
	ExpiresAt string               `json:"expires_at"`
	Expired   bool                 `json:"expired"`
	Plugins   []wpkg.CatalogPlugin `json:"plugins"`
}

func (m *Manager) maxPayloadBytes() int64 {
	mb := m.maxPluginMB
	if mb <= 0 {
		mb = wpkg.DefaultMaxMB
	}
	return int64(mb) << 20
}

func (m *Manager) pluginsDir() string {
	if m.dataDir == "" {
		return ""
	}
	return filepath.Join(m.dataDir, "plugins")
}

func (m *Manager) stagingRoot() string {
	if m.dataDir == "" {
		return ""
	}
	return filepath.Join(m.dataDir, "plugins", ".staging")
}

// isBlockedAddr rejects loopback, private (RFC 1918 / ULA), link-local,
// multicast, and unspecified IP addresses (including IPv4-mapped IPv6).
func isBlockedAddr(a netip.Addr) bool {
	a = a.Unmap()
	return !a.IsValid() ||
		a.IsLoopback() ||
		a.IsPrivate() ||
		a.IsLinkLocalUnicast() ||
		a.IsLinkLocalMulticast() ||
		a.IsMulticast() ||
		a.IsUnspecified()
}

func newSafeHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 15 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return ErrSSRFBlocked
			}
			addr, err := netip.ParseAddr(host)
			if err != nil || isBlockedAddr(addr) {
				return fmt.Errorf("%w: %s", ErrSSRFBlocked, host)
			}
			return nil
		},
	}
	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		DisableKeepAlives:     true,
	}
	return &http.Client{
		Timeout:   httpTimeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return ErrSSRFBlocked
			}
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			req.Header.Del("Referer")
			req.Header.Set("User-Agent", wpkgUserAgent)
			return nil
		},
	}
}

func (m *Manager) httpClientOrDefault() *http.Client {
	if m.httpClient != nil {
		return m.httpClient
	}
	return newSafeHTTPClient()
}

func (m *Manager) fetchHTTPS(ctx context.Context, rawURL string, maxBytes int64, etag string) ([]byte, string, int, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return nil, "", 0, ErrSSRFBlocked
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("User-Agent", wpkgUserAgent)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := m.httpClientOrDefault().Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return nil, resp.Header.Get("ETag"), resp.StatusCode, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", resp.StatusCode, fmt.Errorf("http status %d from %s", resp.StatusCode, u.Host)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", resp.StatusCode, err
	}
	if int64(len(body)) > maxBytes {
		return nil, "", resp.StatusCode, wpkg.ErrTooLarge
	}
	return body, resp.Header.Get("ETag"), resp.StatusCode, nil
}

// ResolveSourceURL normalizes "owner/repo[@tag]", "https://...", or a catalog plugin ID.
func (m *Manager) ResolveSourceURL(ctx context.Context, src string) (string, string, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return "", "", errors.New("empty plugin source")
	}
	if strings.HasPrefix(src, "https://") {
		return src, "", nil
	}
	if strings.HasPrefix(src, "http://") {
		return "", "", ErrSSRFBlocked
	}
	// owner/repo[@tag]
	if strings.Contains(src, "/") {
		repoPart, tag, hasTag := strings.Cut(src, "@")
		repoPart = strings.TrimPrefix(repoPart, "github.com/")
		owner, repo, ok := strings.Cut(repoPart, "/")
		if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
			return "", "", fmt.Errorf("invalid repository source %q (expected owner/repo[@tag])", src)
		}
		if hasTag {
			if tag == "" || strings.ContainsAny(tag, "/?#\\") {
				return "", "", fmt.Errorf("invalid tag %q", tag)
			}
			return fmt.Sprintf("https://github.com/%s/%s/releases/download/%s/plugin.wpkg",
				url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(tag)), "", nil
		}
		return fmt.Sprintf("https://github.com/%s/%s/releases/latest/download/plugin.wpkg",
			url.PathEscape(owner), url.PathEscape(repo)), "", nil
	}

	// Lookup by plugin ID in subscribed catalogs (fail-closed if expired).
	cats, err := m.ListCatalogs(ctx)
	if err != nil {
		return "", "", err
	}
	for _, c := range cats {
		for _, p := range c.Plugins {
			if p.ID == src {
				if c.Expired {
					return "", "", fmt.Errorf("%w: catalog %q for plugin %q is expired; refresh or remove it", ErrCatalogExpired, c.ID, src)
				}
				u, _, err := m.ResolveSourceURL(ctx, p.Source)
				return u, p.PubKey, err
			}
		}
	}
	return "", "", fmt.Errorf("plugin %q not found in subscribed catalogs", src)
}

func (m *Manager) currentInstalledMeta(ctx context.Context) (map[string]InstalledMeta, int, error) {
	out := make(map[string]InstalledMeta)
	for _, p := range m.registered {
		mf := p.Manifest()
		out[mf.ID] = InstalledMeta{ID: mf.ID, Version: mf.Version, BuiltIn: true}
	}
	rows, err := m.db.QueryContext(ctx, `SELECT id, version, pubkey, manifest_json FROM installed_plugins`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	wasmRAM := 0
	for rows.Next() {
		var id, ver, pub, mfJSON string
		if err := rows.Scan(&id, &ver, &pub, &mfJSON); err != nil {
			return nil, 0, err
		}
		var mf wasmplug.Manifest
		if err := json.Unmarshal([]byte(mfJSON), &mf); err == nil {
			wasmRAM += mf.EffectiveMemoryMB()
		}
		out[id] = InstalledMeta{ID: id, Version: ver, PubKey: pub, Manifest: mf}
	}
	return out, wasmRAM, rows.Err()
}

func (m *Manager) cleanupStaleStaging() {
	root := m.stagingRoot()
	if root == "" {
		return
	}
	now := time.Now()
	m.planMu.Lock()
	for id, sp := range m.plans {
		if now.After(sp.ExpiresAt) {
			_ = os.RemoveAll(sp.Dir)
			delete(m.plans, id)
		}
	}
	m.planMu.Unlock()

	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	m.planMu.Lock()
	activeDirs := make(map[string]bool, len(m.plans))
	for id := range m.plans {
		activeDirs[id] = true
	}
	m.planMu.Unlock()
	for _, e := range entries {
		if !activeDirs[e.Name()] {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// PlanRemote downloads the plugin and its declared third-party dependencies
// into staging, verifies Ed25519ph signatures + DAG + TOFU + RAM, and returns an InstallPlan.
func (m *Manager) PlanRemote(ctx context.Context, userID int64, source string, opts ResolveOptions) (*InstallPlan, error) {
	if m.dataDir == "" {
		return nil, errors.New("data directory not configured")
	}
	m.cleanupStaleStaging()

	planID, err := randomHex(12)
	if err != nil {
		return nil, err
	}
	stageDir := filepath.Join(m.stagingRoot(), planID)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return nil, err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(stageDir)
		}
	}()

	installed, wasmRAM, err := m.currentInstalledMeta(ctx)
	if err != nil {
		return nil, err
	}
	opts.HostRAMMB = wasmplug.ReadHostMemoryMB()
	opts.ExistingWasmMB = wasmRAM

	cands := make(map[string]CandidatePackage)
	var rootID string

	var fetchRecursive func(src, expectedPub string) (string, error)
	fetchRecursive = func(src, expectedPub string) (string, error) {
		if len(cands) >= MaxPlanNodes {
			return "", fmt.Errorf("plan exceeds maximum of %d plugins", MaxPlanNodes)
		}
		dlURL, catPub, err := m.ResolveSourceURL(ctx, src)
		if err != nil {
			return "", err
		}
		if expectedPub == "" {
			expectedPub = catPub
		}
		raw, _, _, err := m.fetchHTTPS(ctx, dlURL, m.maxPayloadBytes()+int64(wpkg.HeaderSize+wpkg.MaxManifest), "")
		if err != nil {
			return "", err
		}
		pkg, err := wpkg.Open(bytes.NewReader(raw), wpkg.OpenOptions{
			MaxPayloadBytes:  m.maxPayloadBytes(),
			RequireSignature: true,
		})
		if err != nil {
			return "", fmt.Errorf("verify %s: %w", src, err)
		}
		if expectedPub != "" && pkg.PubKeyHex != expectedPub {
			return "", fmt.Errorf("plugin pubkey %s does not match catalog key %s", pkg.PubKeyHex, expectedPub)
		}
		mf, err := wasmplug.ParseManifest(pkg.ManifestRaw)
		if err != nil {
			return "", err
		}
		if existing, dup := cands[mf.ID]; dup {
			if existing.ContentSHA256 != pkg.ContentSHA256 {
				return "", fmt.Errorf("conflicting candidates for plugin %q", mf.ID)
			}
			return mf.ID, nil
		}
		if err := os.WriteFile(filepath.Join(stageDir, mf.ID+".wpkg"), raw, 0o600); err != nil {
			return "", err
		}
		cands[mf.ID] = CandidatePackage{
			Manifest:      mf,
			Source:        src,
			PubKey:        pkg.PubKeyHex,
			Signed:        pkg.Signed,
			ContentSHA256: pkg.ContentSHA256,
		}
		for _, dep := range mf.Requires {
			if ex, ok := installed[dep.ID]; ok {
				if match, err := MatchConstraint(ex.Version, dep.Version); err == nil && match {
					continue
				}
			}
			if strings.TrimSpace(dep.Source) == "" {
				return "", fmt.Errorf("%w: %q (required by %q)", ErrMissingSource, dep.ID, mf.ID)
			}
			if _, err := fetchRecursive(dep.Source, ""); err != nil {
				return "", err
			}
		}
		return mf.ID, nil
	}

	rootID, err = fetchRecursive(source, "")
	if err != nil {
		return nil, err
	}

	res, err := ResolveDAG(rootID, cands, installed, opts)
	if err != nil {
		return nil, err
	}
	plan, err := m.storeStagingPlan(planID, userID, rootID, stageDir, res, opts)
	if err != nil {
		return nil, err
	}
	cleanupOnErr = false
	return plan, nil
}

// PlanOffline validates an uploaded/local .wpkg stream (unsigned allowed only
// when uncompressed) into staging and returns an InstallPlan.
func (m *Manager) PlanOffline(ctx context.Context, userID int64, r io.Reader, opts ResolveOptions) (*InstallPlan, error) {
	if m.dataDir == "" {
		return nil, errors.New("data directory not configured")
	}
	m.cleanupStaleStaging()

	maxBytes := m.maxPayloadBytes() + wpkg.HeaderSize + int64(wpkg.MaxManifest)
	raw, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, wpkg.ErrTooLarge
	}

	pkg, err := wpkg.Open(bytes.NewReader(raw), wpkg.OpenOptions{
		MaxPayloadBytes:  m.maxPayloadBytes(),
		RequireSignature: false,
	})
	if err != nil {
		return nil, err
	}
	mf, err := wasmplug.ParseManifest(pkg.ManifestRaw)
	if err != nil {
		return nil, err
	}

	installed, wasmRAM, err := m.currentInstalledMeta(ctx)
	if err != nil {
		return nil, err
	}
	opts.HostRAMMB = wasmplug.ReadHostMemoryMB()
	opts.ExistingWasmMB = wasmRAM

	cands := map[string]CandidatePackage{
		mf.ID: {
			Manifest:      mf,
			Source:        "offline",
			PubKey:        pkg.PubKeyHex,
			Signed:        pkg.Signed,
			ContentSHA256: pkg.ContentSHA256,
		},
	}
	res, err := ResolveDAG(mf.ID, cands, installed, opts)
	if err != nil {
		return nil, err
	}

	planID, err := randomHex(12)
	if err != nil {
		return nil, err
	}
	stageDir := filepath.Join(m.stagingRoot(), planID)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stageDir, mf.ID+".wpkg"), raw, 0o600); err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, err
	}

	plan, err := m.storeStagingPlan(planID, userID, mf.ID, stageDir, res, opts)
	if err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, err
	}
	return plan, nil
}

func (m *Manager) storeStagingPlan(planID string, userID int64, rootID, stageDir string, res *ResolveResult, opts ResolveOptions) (*InstallPlan, error) {
	exp := time.Now().Add(stagingTTL)
	m.planMu.Lock()
	defer m.planMu.Unlock()
	if len(m.plans) >= maxActivePlans {
		return nil, errors.New("too many pending install plans; wait or cancel")
	}
	m.plans[planID] = &stagedPlan{
		ID:        planID,
		UserID:    userID,
		RootID:    rootID,
		Nodes:     res.Order,
		Dir:       stageDir,
		ExpiresAt: exp,
		AllowDown: opts.AllowDowngrade,
		TrustKey:  opts.TrustNewKey,
	}
	return &InstallPlan{
		PlanID:      planID,
		RootID:      rootID,
		Nodes:       res.Order,
		Warnings:    res.Warnings,
		RAMWarnings: res.RAMWarnings,
		ExpiresAt:   exp,
	}, nil
}

// CommitPlan installs all staged packages atomically across four phases:
// 1. Verify integrity, compile every WASM sandbox, and write versioned directories.
// 2. Switch all installed_plugins rows in a single SQLite transaction.
// 3. Activate the prepared sandboxes in memory.
// 4. Clean up superseded versioned directories (also reconciled on startup).
func (m *Manager) CommitPlan(ctx context.Context, userID int64, planID string) ([]PlanNode, error) {
	m.planMu.Lock()
	sp, ok := m.plans[planID]
	if ok {
		if sp.UserID != userID || time.Now().After(sp.ExpiresAt) {
			ok = false
		} else {
			delete(m.plans, planID)
		}
	}
	m.planMu.Unlock()
	if !ok {
		return nil, ErrPlanNotFound
	}
	defer os.RemoveAll(sp.Dir)

	pDir := m.pluginsDir()
	if err := os.MkdirAll(pDir, 0o700); err != nil {
		return nil, err
	}

	type stagedInstall struct {
		node     PlanNode
		mf       wasmplug.Manifest
		mfRaw    []byte
		absDir   string
		relPath  string
		prepared *preparedWASM
	}

	staged := make([]stagedInstall, 0, len(sp.Nodes))
	rollbackStaged := func() {
		for _, s := range staged {
			if s.prepared != nil && s.prepared.sb != nil {
				_ = s.prepared.sb.Close(ctx)
			}
			_ = os.RemoveAll(s.absDir)
		}
	}

	// Phase 1: Validate, compile, and durably stage all packages into versioned dirs.
	for _, node := range sp.Nodes {
		stagedFile := filepath.Join(sp.Dir, node.ID+".wpkg")
		raw, err := os.ReadFile(stagedFile)
		if err != nil {
			rollbackStaged()
			return nil, fmt.Errorf("read staged %s: %w", node.ID, err)
		}
		pkg, err := wpkg.Open(bytes.NewReader(raw), wpkg.OpenOptions{
			MaxPayloadBytes:  m.maxPayloadBytes(),
			RequireSignature: node.Signed,
		})
		if err != nil {
			rollbackStaged()
			return nil, err
		}
		if pkg.ContentSHA256 != node.ContentSHA256 {
			rollbackStaged()
			return nil, fmt.Errorf("integrity mismatch for staged %s", node.ID)
		}
		mf, err := wasmplug.ParseManifest(pkg.ManifestRaw)
		if err != nil {
			rollbackStaged()
			return nil, err
		}

		// Compile & verify in wazero BEFORE mutating DB or removing previous version.
		pw, err := m.compileWASM(ctx, mf, pkg.WASM)
		if err != nil {
			rollbackStaged()
			return nil, fmt.Errorf("activate %s (rolled back): %w", node.ID, err)
		}

		absDir, relPath, err := versionedDir(pDir, node.ID, node.ContentSHA256)
		if err != nil {
			_ = pw.sb.Close(ctx)
			rollbackStaged()
			return nil, err
		}
		if err := writeFileDurable(filepath.Join(absDir, "plugin.wpkg"), raw); err != nil {
			_ = pw.sb.Close(ctx)
			_ = os.RemoveAll(absDir)
			rollbackStaged()
			return nil, err
		}

		staged = append(staged, stagedInstall{
			node:     node,
			mf:       mf,
			mfRaw:    pkg.ManifestRaw,
			absDir:   absDir,
			relPath:  relPath,
			prepared: pw,
		})
	}

	// Capture old versioned directories so we can clean them after commit.
	oldDirs := make([]string, 0, len(staged))
	for _, s := range staged {
		var oldRel string
		if err := m.db.QueryRowContext(ctx, `SELECT wpkg_path FROM installed_plugins WHERE id = ?`, s.node.ID).Scan(&oldRel); err == nil && oldRel != "" {
			oldAbs := filepath.Dir(filepath.Clean(filepath.Join(pDir, oldRel)))
			if oldAbs != s.absDir && strings.HasPrefix(oldAbs, pDir+string(filepath.Separator)) {
				oldDirs = append(oldDirs, oldAbs)
			}
		}
	}

	// Phase 2: Switch ALL packages in a single SQLite transaction.
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		rollbackStaged()
		return nil, err
	}
	for _, s := range staged {
		capsJSON, _ := json.Marshal(s.mf.Capabilities)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO plugins(id, enabled, granted_caps) VALUES (?, 1, ?)
			ON CONFLICT(id) DO UPDATE SET granted_caps = excluded.granted_caps`,
			s.node.ID, string(capsJSON)); err != nil {
			_ = tx.Rollback()
			rollbackStaged()
			return nil, fmt.Errorf("register wasm plugin %s: %w", s.node.ID, err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO installed_plugins(id, version, source, pubkey, content_sha256, wpkg_path, manifest_json, installed_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, strftime('%Y-%m-%dT%H:%M:%SZ','now'), strftime('%Y-%m-%dT%H:%M:%SZ','now'))
			ON CONFLICT(id) DO UPDATE SET
				version        = excluded.version,
				source         = excluded.source,
				pubkey         = excluded.pubkey,
				content_sha256 = excluded.content_sha256,
				wpkg_path      = excluded.wpkg_path,
				manifest_json  = excluded.manifest_json,
				updated_at     = strftime('%Y-%m-%dT%H:%M:%SZ','now')`,
			s.node.ID, s.node.Version, s.node.Source, s.node.PubKey, s.node.ContentSHA256, s.relPath, string(s.mfRaw)); err != nil {
			_ = tx.Rollback()
			rollbackStaged()
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		rollbackStaged()
		return nil, err
	}

	// Phase 3: Activate prepared sandboxes in memory.
	for _, s := range staged {
		m.activateWASM(ctx, s.prepared)
		m.log.Info("audit: plugin installed",
			"plugin", s.node.ID, "version", s.node.Version, "source", s.node.Source,
			"pubkey", s.node.PubKey, "content_sha256", s.node.ContentSHA256, "user_id", userID)
	}

	// Phase 4: Best-effort cleanup of superseded directories.
	for _, oldDir := range oldDirs {
		// Never delete the plugin root itself (e.g. legacy non-versioned layout <id>/plugin.wpkg).
		if filepath.Dir(oldDir) == pDir {
			_ = os.Remove(filepath.Join(oldDir, "plugin.wpkg"))
			continue
		}
		_ = os.RemoveAll(oldDir)
	}
	return sp.Nodes, nil
}

// RemovePlugin uninstalls a WASM plugin (and dependents if cascade=true).
// By default plugin_kv is preserved; purge=true deletes the plugins row (cascading plugin_kv).
func (m *Manager) RemovePlugin(ctx context.Context, id string, purge, cascade bool) ([]string, error) {
	for _, p := range m.registered {
		if p.Manifest().ID == id {
			return nil, ErrPluginEssential
		}
	}
	installed, _, err := m.currentInstalledMeta(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := installed[id]; !ok {
		return nil, ErrPluginNotFound
	}
	order, err := CheckDependents(id, installed, cascade)
	if err != nil {
		return nil, err
	}

	for _, remID := range order {
		_ = m.UnloadWASM(ctx, remID)
		if pDir := m.pluginsDir(); pDir != "" {
			_ = os.RemoveAll(filepath.Join(pDir, remID))
		}
		if _, err := m.db.ExecContext(ctx, `DELETE FROM installed_plugins WHERE id = ?`, remID); err != nil {
			return nil, err
		}
		if purge {
			if _, err := m.db.ExecContext(ctx, `DELETE FROM plugins WHERE id = ?`, remID); err != nil {
				return nil, err
			}
		} else {
			if _, err := m.db.ExecContext(ctx, `UPDATE plugins SET enabled = 0 WHERE id = ?`, remID); err != nil {
				return nil, err
			}
		}
		m.extMu.Lock()
		delete(m.wasmErrors, remID)
		m.extMu.Unlock()
		m.log.Info("audit: plugin removed", "plugin", remID, "purge", purge, "cascade", cascade)
	}
	return order, nil
}

func (m *Manager) checkWASMDepsActive(ctx context.Context, mf wasmplug.Manifest) error {
	if len(mf.Requires) == 0 {
		return nil
	}
	installed, _, err := m.currentInstalledMeta(ctx)
	if err != nil {
		return err
	}
	enabledMap, err := m.loadEnabledMap(ctx)
	if err != nil {
		return err
	}
	m.extMu.RLock()
	defer m.extMu.RUnlock()
	for _, dep := range mf.Requires {
		meta, ok := installed[dep.ID]
		if !ok {
			return fmt.Errorf("missing required plugin %q", dep.ID)
		}
		if meta.BuiltIn {
			if en, exists := enabledMap[dep.ID]; exists && !en {
				return fmt.Errorf("required built-in plugin %q is disabled", dep.ID)
			}
			continue
		}
		if _, active := m.wasmPlugins[dep.ID]; !active {
			return fmt.Errorf("required WASM plugin %q is not active", dep.ID)
		}
	}
	return nil
}

// LoadInstalledWASM loads all enabled installed WASM plugins at server startup
// in topological dependency order. Tampered or dependency-broken packages are
// isolated (logged + recorded in wasmErrors) without stopping the server.
func (m *Manager) LoadInstalledWASM(ctx context.Context) {
	m.cleanupStaleStaging()
	if m.dataDir == "" {
		return
	}
	m.reconcileWASMDirs(ctx)
	rows, err := m.db.QueryContext(ctx, `
		SELECT ip.id, ip.pubkey, ip.content_sha256, ip.wpkg_path, ip.manifest_json, p.enabled
		FROM installed_plugins ip
		JOIN plugins p ON p.id = ip.id`)
	if err != nil {
		m.log.Error("query installed wasm plugins", "err", err)
		return
	}
	type row struct {
		id, pub, sha, rel string
		mf                wasmplug.Manifest
		enabled           int
	}
	byID := make(map[string]row)
	for rows.Next() {
		var r row
		var mfJSON string
		if err := rows.Scan(&r.id, &r.pub, &r.sha, &r.rel, &mfJSON, &r.enabled); err == nil {
			_ = json.Unmarshal([]byte(mfJSON), &r.mf)
			byID[r.id] = r
		}
	}
	_ = rows.Close()

	// Topological sort over enabled installed WASM plugins.
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(byID))
	var order []row
	var visit func(id string)
	visit = func(id string) {
		if state[id] != unvisited {
			return
		}
		state[id] = visiting
		r, ok := byID[id]
		if !ok || r.enabled == 0 {
			state[id] = visited
			return
		}
		for _, dep := range r.mf.Requires {
			if _, isWASM := byID[dep.ID]; isWASM {
				visit(dep.ID)
			}
		}
		state[id] = visited
		order = append(order, r)
	}
	var ids []string
	for id := range byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		visit(id)
	}

	for _, item := range order {
		if err := m.checkWASMDepsActive(ctx, item.mf); err != nil {
			m.log.Error("wasm plugin dependency unsatisfied; isolating plugin", "plugin", item.id, "err", err)
			m.extMu.Lock()
			m.wasmErrors[item.id] = err.Error()
			m.extMu.Unlock()
			continue
		}
		if err := m.loadOneInstalledWASM(ctx, item.id, item.pub, item.sha, item.rel); err != nil {
			m.log.Error("wasm plugin integrity/load failed; isolating plugin", "plugin", item.id, "err", err)
			m.extMu.Lock()
			m.wasmErrors[item.id] = err.Error()
			m.extMu.Unlock()
		}
	}
}

func (m *Manager) loadOneInstalledWASM(ctx context.Context, id, expectedPub, expectedSHA, relPath string) error {
	fullPath := filepath.Join(m.pluginsDir(), filepath.Clean(relPath))
	if !strings.HasPrefix(fullPath, m.pluginsDir()+string(filepath.Separator)) {
		return errors.New("invalid wpkg path")
	}
	f, err := os.Open(fullPath)
	if err != nil {
		return err
	}
	defer f.Close()

	pkg, err := wpkg.Open(f, wpkg.OpenOptions{
		MaxPayloadBytes:  m.maxPayloadBytes(),
		RequireSignature: expectedPub != "",
	})
	if err != nil {
		return err
	}
	if pkg.ContentSHA256 != expectedSHA {
		return fmt.Errorf("content_sha256 mismatch (file tampered)")
	}
	if pkg.PubKeyHex != expectedPub {
		return fmt.Errorf("pubkey mismatch")
	}
	mf, err := wasmplug.ParseManifest(pkg.ManifestRaw)
	if err != nil {
		return err
	}
	if mf.ID != id {
		return fmt.Errorf("manifest id %q != %q", mf.ID, id)
	}
	if err := m.LoadWASM(ctx, mf, pkg.WASM); err != nil {
		return err
	}
	m.extMu.Lock()
	delete(m.wasmErrors, id)
	m.extMu.Unlock()
	return nil
}

// AddCatalog fetches, verifies, TOFU-pins, and stores a signed catalog.json.
func (m *Manager) AddCatalog(ctx context.Context, rawURL string) (*CatalogInfo, error) {
	raw, etag, _, err := m.fetchHTTPS(ctx, rawURL, wpkg.MaxCatalogBytes, "")
	if err != nil {
		return nil, err
	}
	vc, err := wpkg.VerifyCatalog(raw, time.Now())
	if err != nil {
		return nil, err
	}

	var existingPub string
	var existingSerial uint64
	err = m.db.QueryRowContext(ctx, `SELECT pubkey, serial FROM plugin_catalogs WHERE id = ?`, vc.Payload.ID).Scan(&existingPub, &existingSerial)
	if err == nil {
		if existingPub != vc.PubKeyHex {
			return nil, fmt.Errorf("%w for catalog %q", ErrTOFUKeyMismatch, vc.Payload.ID)
		}
		if vc.Payload.Serial < existingSerial {
			return nil, fmt.Errorf("catalog %q serial rollback (%d < %d)", vc.Payload.ID, vc.Payload.Serial, existingSerial)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	if _, err := m.db.ExecContext(ctx, `
		INSERT INTO plugin_catalogs(id, name, url, pubkey, serial, expires_at, etag, cached_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, strftime('%Y-%m-%dT%H:%M:%SZ','now'))
		ON CONFLICT(id) DO UPDATE SET
			name        = excluded.name,
			url         = excluded.url,
			serial      = excluded.serial,
			expires_at  = excluded.expires_at,
			etag        = excluded.etag,
			cached_json = excluded.cached_json,
			updated_at  = strftime('%Y-%m-%dT%H:%M:%SZ','now')`,
		vc.Payload.ID, vc.Payload.Name, rawURL, vc.PubKeyHex, vc.Payload.Serial,
		vc.Payload.ExpiresAt.UTC().Format(time.RFC3339), etag, string(vc.PayloadRaw),
	); err != nil {
		return nil, err
	}

	return &CatalogInfo{
		ID:        vc.Payload.ID,
		Name:      vc.Payload.Name,
		URL:       rawURL,
		PubKey:    vc.PubKeyHex,
		Serial:    vc.Payload.Serial,
		ExpiresAt: vc.Payload.ExpiresAt.UTC().Format(time.RFC3339),
		Expired:   vc.Expired,
		Plugins:   vc.Payload.Plugins,
	}, nil
}

// RefreshCatalog re-fetches a subscribed catalog (respecting ETag, TOFU, serial, expires_at).
func (m *Manager) RefreshCatalog(ctx context.Context, id string) (*CatalogInfo, error) {
	var rawURL, pub, etag string
	var serial uint64
	err := m.db.QueryRowContext(ctx,
		`SELECT url, pubkey, serial, etag FROM plugin_catalogs WHERE id = ?`, id,
	).Scan(&rawURL, &pub, &serial, &etag)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPluginNotFound
	}
	if err != nil {
		return nil, err
	}
	raw, newETag, status, err := m.fetchHTTPS(ctx, rawURL, wpkg.MaxCatalogBytes, etag)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotModified {
		cats, err := m.ListCatalogs(ctx)
		if err != nil {
			return nil, err
		}
		for i := range cats {
			if cats[i].ID == id {
				return &cats[i], nil
			}
		}
		return nil, ErrPluginNotFound
	}
	vc, err := wpkg.VerifyCatalog(raw, time.Now())
	if err != nil {
		return nil, err
	}
	if vc.PubKeyHex != pub {
		return nil, fmt.Errorf("%w for catalog %q", ErrTOFUKeyMismatch, id)
	}
	if vc.Payload.Serial < serial {
		return nil, fmt.Errorf("catalog %q serial rollback (%d < %d)", id, vc.Payload.Serial, serial)
	}
	if _, err := m.db.ExecContext(ctx, `
		UPDATE plugin_catalogs SET name=?, serial=?, expires_at=?, etag=?, cached_json=?, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now')
		WHERE id=?`,
		vc.Payload.Name, vc.Payload.Serial, vc.Payload.ExpiresAt.UTC().Format(time.RFC3339),
		newETag, string(vc.PayloadRaw), id,
	); err != nil {
		return nil, err
	}
	return &CatalogInfo{
		ID:        vc.Payload.ID,
		Name:      vc.Payload.Name,
		URL:       rawURL,
		PubKey:    vc.PubKeyHex,
		Serial:    vc.Payload.Serial,
		ExpiresAt: vc.Payload.ExpiresAt.UTC().Format(time.RFC3339),
		Expired:   vc.Expired,
		Plugins:   vc.Payload.Plugins,
	}, nil
}

// ListCatalogs returns all subscribed catalogs with their expiration status.
func (m *Manager) ListCatalogs(ctx context.Context) ([]CatalogInfo, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT id, name, url, pubkey, serial, expires_at, cached_json FROM plugin_catalogs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now()
	out := make([]CatalogInfo, 0)
	for rows.Next() {
		var c CatalogInfo
		var cached string
		if err := rows.Scan(&c.ID, &c.Name, &c.URL, &c.PubKey, &c.Serial, &c.ExpiresAt, &cached); err != nil {
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339, c.ExpiresAt); err == nil {
			c.Expired = now.After(t)
		}
		var payload wpkg.CatalogPayload
		if cached != "" && json.Unmarshal([]byte(cached), &payload) == nil {
			c.Plugins = payload.Plugins
		}
		if c.Plugins == nil {
			c.Plugins = []wpkg.CatalogPlugin{}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RemoveCatalog deletes a subscribed catalog.
func (m *Manager) RemoveCatalog(ctx context.Context, id string) error {
	res, err := m.db.ExecContext(ctx, `DELETE FROM plugin_catalogs WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrPluginNotFound
	}
	return nil
}

// ListInstalledWASM returns metadata for all installed WASM plugins (for CLI/update).
func (m *Manager) ListInstalledWASM(ctx context.Context) ([]PlanNode, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT id, version, source, pubkey, content_sha256 FROM installed_plugins ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlanNode
	for rows.Next() {
		var n PlanNode
		if err := rows.Scan(&n.ID, &n.Version, &n.Source, &n.PubKey, &n.ContentSHA256); err != nil {
			return nil, err
		}
		n.Signed = n.PubKey != ""
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b PlanNode) int { return strings.Compare(a.ID, b.ID) })
	return out, rows.Err()
}
