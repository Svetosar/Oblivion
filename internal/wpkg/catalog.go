// SPDX-License-Identifier: AGPL-3.0-or-later

package wpkg

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

const (
	MaxCatalogBytes = 1 << 20 // 1 MiB
	MaxCatalogTTL   = 90 * 24 * time.Hour
)

var catalogIDRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,47}$`)

var (
	ErrCatalogSignature = errors.New("wpkg: invalid catalog signature")
	ErrCatalogExpired   = errors.New("wpkg: catalog has expired")
)

// CatalogPlugin describes a plugin entry inside a signed community catalog.
type CatalogPlugin struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	Version      string `json:"version"`
	Source       string `json:"source"` // owner/repo[@tag] or https://.../plugin.wpkg
	PubKey       string `json:"pubkey"` // hex Ed25519 pubkey
	MinHostRAMMB int    `json:"min_host_ram_mb,omitempty"`
}

// CatalogPayload is the signed body of a catalog.json file.
type CatalogPayload struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Serial    uint64          `json:"serial"`
	ExpiresAt time.Time       `json:"expires_at"`
	Plugins   []CatalogPlugin `json:"plugins"`
}

// SignedCatalog is the outer envelope of a catalog.json file.
type SignedCatalog struct {
	Version   int             `json:"version"`
	PubKey    string          `json:"pubkey"`
	Signature string          `json:"signature"`
	Payload   json.RawMessage `json:"payload"`
}

// VerifiedCatalog is the verified result of VerifyCatalog.
type VerifiedCatalog struct {
	PubKeyHex  string
	Payload    CatalogPayload
	PayloadRaw []byte
	Expired    bool
}

// SignCatalog encodes and signs a CatalogPayload with Ed25519ph (SHA-512, Context: CatalogCtx).
func SignCatalog(payload CatalogPayload, priv ed25519.PrivateKey) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("wpkg: invalid ed25519 private key size")
	}
	if !catalogIDRe.MatchString(payload.ID) || payload.Name == "" || payload.Serial == 0 {
		return nil, errors.New("wpkg: invalid catalog id, name, or serial")
	}
	if payload.ExpiresAt.IsZero() {
		return nil, errors.New("wpkg: catalog expires_at is required")
	}
	payloadRaw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha512.Sum512(payloadRaw)
	sig, err := priv.Sign(nil, sum[:], &ed25519.Options{
		Hash:    crypto.SHA512,
		Context: CatalogCtx,
	})
	if err != nil {
		return nil, err
	}
	env := SignedCatalog{
		Version:   int(FormatVersion),
		PubKey:    hex.EncodeToString(priv.Public().(ed25519.PublicKey)),
		Signature: hex.EncodeToString(sig),
		Payload:   payloadRaw,
	}
	return json.Marshal(env)
}

// VerifyCatalog verifies the signature and structural invariants of a catalog.json file.
// If the catalog is validly signed but expired relative to now, it returns the
// VerifiedCatalog with Expired=true and ErrCatalogExpired.
func VerifyCatalog(raw []byte, now time.Time) (*VerifiedCatalog, error) {
	if len(raw) == 0 || len(raw) > MaxCatalogBytes {
		return nil, fmt.Errorf("wpkg: catalog size %d out of range", len(raw))
	}
	var env SignedCatalog
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return nil, fmt.Errorf("wpkg: parse catalog envelope: %w", err)
	}
	if env.Version != int(FormatVersion) {
		return nil, fmt.Errorf("wpkg: unsupported catalog version %d", env.Version)
	}
	pub, err := hex.DecodeString(env.PubKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, ErrCatalogSignature
	}
	sig, err := hex.DecodeString(env.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, ErrCatalogSignature
	}
	if len(env.Payload) == 0 {
		return nil, ErrCatalogSignature
	}

	sum := sha512.Sum512(env.Payload)
	if err := ed25519.VerifyWithOptions(pub, sum[:], sig, &ed25519.Options{
		Hash:    crypto.SHA512,
		Context: CatalogCtx,
	}); err != nil {
		return nil, ErrCatalogSignature
	}

	var p CatalogPayload
	pdec := json.NewDecoder(bytes.NewReader(env.Payload))
	pdec.DisallowUnknownFields()
	if err := pdec.Decode(&p); err != nil {
		return nil, fmt.Errorf("wpkg: parse catalog payload: %w", err)
	}
	if !catalogIDRe.MatchString(p.ID) || p.Name == "" || p.Serial == 0 || p.ExpiresAt.IsZero() {
		return nil, errors.New("wpkg: invalid catalog payload metadata")
	}
	if p.ExpiresAt.After(now.Add(MaxCatalogTTL)) {
		return nil, errors.New("wpkg: catalog expires_at exceeds 90-day maximum")
	}

	vc := &VerifiedCatalog{
		PubKeyHex:  hex.EncodeToString(pub),
		Payload:    p,
		PayloadRaw: env.Payload,
		Expired:    now.After(p.ExpiresAt),
	}
	if vc.Expired {
		return vc, ErrCatalogExpired
	}
	return vc, nil
}
