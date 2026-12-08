// SPDX-License-Identifier: AGPL-3.0-or-later

package wpkg

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/argon2"
)

const keyFormatVersion = 1

type keyFile struct {
	Version   int    `json:"version"`
	Alg       string `json:"alg"`
	Public    string `json:"public"`
	Encrypted bool   `json:"encrypted"`
	Salt      string `json:"salt,omitempty"`
	Nonce     string `json:"nonce,omitempty"`
	Seed      string `json:"seed"`
}

// GenerateKey creates a new Ed25519 signing keypair using crypto/rand.Reader.
func GenerateKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// MarshalPrivateKey serializes an Ed25519 private key. When passphrase is
// non-empty, the 32-byte seed is encrypted with Argon2id + AES-256-GCM.
func MarshalPrivateKey(priv ed25519.PrivateKey, passphrase []byte) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("wpkg: invalid ed25519 private key size")
	}
	pub := priv.Public().(ed25519.PublicKey)
	seed := priv.Seed()

	kf := keyFile{
		Version: keyFormatVersion,
		Alg:     "ed25519",
		Public:  hex.EncodeToString(pub),
	}

	if len(passphrase) > 0 {
		var salt [16]byte
		if _, err := io.ReadFull(rand.Reader, salt[:]); err != nil {
			return nil, err
		}
		key := argon2.IDKey(passphrase, salt[:], 2, 19*1024, 1, 32)
		blk, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(blk)
		if err != nil {
			return nil, err
		}
		nonce := make([]byte, gcm.NonceSize())
		if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
			return nil, err
		}
		ct := gcm.Seal(nil, nonce, seed, []byte(kf.Public))
		kf.Encrypted = true
		kf.Salt = hex.EncodeToString(salt[:])
		kf.Nonce = hex.EncodeToString(nonce)
		kf.Seed = hex.EncodeToString(ct)
	} else {
		kf.Seed = hex.EncodeToString(seed)
	}

	out, err := json.MarshalIndent(kf, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// UnmarshalPrivateKey parses and decrypts (if encrypted) a key file produced by MarshalPrivateKey.
func UnmarshalPrivateKey(data, passphrase []byte) (ed25519.PrivateKey, error) {
	var kf keyFile
	if err := json.Unmarshal(data, &kf); err != nil {
		return nil, fmt.Errorf("wpkg: parse key file: %w", err)
	}
	if kf.Version != keyFormatVersion || kf.Alg != "ed25519" {
		return nil, errors.New("wpkg: unsupported key file version or algorithm")
	}
	seedBytes, err := hex.DecodeString(kf.Seed)
	if err != nil {
		return nil, fmt.Errorf("wpkg: decode seed: %w", err)
	}

	var seed []byte
	if kf.Encrypted {
		if len(passphrase) == 0 {
			return nil, errors.New("wpkg: key file is encrypted; passphrase required")
		}
		salt, err := hex.DecodeString(kf.Salt)
		if err != nil || len(salt) != 16 {
			return nil, errors.New("wpkg: invalid key salt")
		}
		nonce, err := hex.DecodeString(kf.Nonce)
		if err != nil {
			return nil, errors.New("wpkg: invalid key nonce")
		}
		key := argon2.IDKey(passphrase, salt, 2, 19*1024, 1, 32)
		blk, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(blk)
		if err != nil {
			return nil, err
		}
		if len(nonce) != gcm.NonceSize() {
			return nil, errors.New("wpkg: invalid key nonce length")
		}
		plain, err := gcm.Open(nil, nonce, seedBytes, []byte(kf.Public))
		if err != nil {
			return nil, errors.New("wpkg: wrong passphrase or corrupted key file")
		}
		seed = plain
	} else {
		seed = seedBytes
	}

	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("wpkg: invalid ed25519 seed size")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	if hex.EncodeToString(priv.Public().(ed25519.PublicKey)) != kf.Public {
		return nil, errors.New("wpkg: key file public key mismatch")
	}
	return priv, nil
}
