// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
)

const (
	prefixLen      = 32
	prefixAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789" // 36 chars; 36^32 ≈ 165 bits
	metaKeyPrefix  = "admin_prefix"
)

var validPrefixRe = regexp.MustCompile(`^[a-z0-9]{16,64}$`)

// GeneratePrefix returns a cryptographically random 32-character [a-z0-9] prefix.
func GeneratePrefix() (string, error) {
	const limit = 252 // 36 * 7: reject >= 252 to avoid modulo bias
	out := make([]byte, prefixLen)
	buf := make([]byte, prefixLen*2)
	i := 0
	for i < prefixLen {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("generate admin prefix: %w", err)
		}
		for _, b := range buf {
			if b >= limit {
				continue
			}
			out[i] = prefixAlphabet[b%byte(len(prefixAlphabet))]
			i++
			if i == prefixLen {
				break
			}
		}
	}
	return string(out), nil
}

// EnsurePrefix returns the stored admin URL prefix from kernel_meta, generating
// and persisting one on first run.
func EnsurePrefix(ctx context.Context, d *sql.DB) (string, error) {
	var cur string
	err := d.QueryRowContext(ctx, `SELECT value FROM kernel_meta WHERE key = ?`, metaKeyPrefix).Scan(&cur)
	if err == nil && validPrefixRe.MatchString(cur) {
		return cur, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read admin prefix: %w", err)
	}
	gen, err := GeneratePrefix()
	if err != nil {
		return "", err
	}
	if _, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO kernel_meta(key, value) VALUES (?, ?)`, metaKeyPrefix, gen); err != nil {
		return "", fmt.Errorf("save admin prefix: %w", err)
	}
	if err := d.QueryRowContext(ctx, `SELECT value FROM kernel_meta WHERE key = ?`, metaKeyPrefix).Scan(&cur); err != nil {
		return "", fmt.Errorf("reload admin prefix: %w", err)
	}
	if !validPrefixRe.MatchString(cur) {
		return RotatePrefix(ctx, d)
	}
	return cur, nil
}

// RotatePrefix replaces the stored admin URL prefix with a new random one.
// The new path takes effect after the server restarts.
func RotatePrefix(ctx context.Context, d *sql.DB) (string, error) {
	gen, err := GeneratePrefix()
	if err != nil {
		return "", err
	}
	_, err = d.ExecContext(ctx,
		`INSERT INTO kernel_meta(key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		metaKeyPrefix, gen)
	if err != nil {
		return "", fmt.Errorf("rotate admin prefix: %w", err)
	}
	return gen, nil
}

// MountPath returns the full admin URL path for prefix (with trailing slash).
func MountPath(prefix string) string {
	return "/" + prefix + "/admin/"
}

// GateCookieName returns the cookie name that proves a client visited the hidden admin URL.
func GateCookieName(secure bool) string {
	if secure {
		return "__Host-ag"
	}
	return "ag"
}

// GateCookieValue derives the gate cookie value from the secret admin prefix.
func GateCookieValue(prefix string) string {
	sum := sha256.Sum256([]byte("admin-gate-v1:" + prefix))
	return hex.EncodeToString(sum[:16])
}
