// SPDX-License-Identifier: AGPL-3.0-or-later

package wpkg

import (
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

var (
	sampleManifest = []byte(`{"id":"demo","name":"Demo","version":"1.0.0","api_version":1}`)
	sampleWASM     = []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00, 0x01, 0x04, 0x01, 0x60}
)

func TestPackOpenSignedCompressedAndRaw(t *testing.T) {
	_, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}

	for _, compress := range []bool{false, true} {
		var buf bytes.Buffer
		if err := Pack(&buf, sampleManifest, sampleWASM, priv, compress); err != nil {
			t.Fatalf("Pack(compress=%v): %v", compress, err)
		}
		// Deterministic build: packing twice must produce identical bytes.
		var buf2 bytes.Buffer
		if err := Pack(&buf2, sampleManifest, sampleWASM, priv, compress); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(buf.Bytes(), buf2.Bytes()) {
			t.Fatalf("Pack(compress=%v) is not deterministic", compress)
		}

		pkg, err := Open(&buf, OpenOptions{RequireSignature: true})
		if err != nil {
			t.Fatalf("Open(compress=%v): %v", compress, err)
		}
		if !pkg.Signed || pkg.PubKeyHex == "" || pkg.ContentSHA256 == "" || pkg.FileSHA256 == "" {
			t.Fatalf("unexpected package metadata: %+v", pkg)
		}
		if !bytes.Equal(pkg.ManifestRaw, sampleManifest) || !bytes.Equal(pkg.WASM, sampleWASM) {
			t.Fatal("unpacked payload mismatch")
		}
	}
}

func TestOpenUnsignedPolicy(t *testing.T) {
	var buf bytes.Buffer
	if err := Pack(&buf, sampleManifest, sampleWASM, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(bytes.NewReader(buf.Bytes()), OpenOptions{RequireSignature: true}); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("expected ErrUnsigned, got %v", err)
	}
	pkg, err := Open(bytes.NewReader(buf.Bytes()), OpenOptions{RequireSignature: false})
	if err != nil {
		t.Fatalf("expected offline unsigned open to succeed, got %v", err)
	}
	if pkg.Signed || pkg.Flags&FlagGzipWASM != 0 {
		t.Fatal("unsigned package must not be marked signed or compressed")
	}
}

func TestOpenSecurityInvariants(t *testing.T) {
	_, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	var base bytes.Buffer
	if err := Pack(&base, sampleManifest, sampleWASM, priv, true); err != nil {
		t.Fatal(err)
	}
	orig := base.Bytes()

	t.Run("trailing_byte", func(t *testing.T) {
		b := append(append([]byte{}, orig...), 0x00)
		if _, err := Open(bytes.NewReader(b), OpenOptions{RequireSignature: true}); !errors.Is(err, ErrTrailingData) {
			t.Fatalf("want ErrTrailingData, got %v", err)
		}
	})

	t.Run("tamper_every_region", func(t *testing.T) {
		for _, off := range []int{4, 8, 40, 104, HeaderSize, len(orig) - 1} {
			b := append([]byte{}, orig...)
			b[off] ^= 0xff
			if _, err := Open(bytes.NewReader(b), OpenOptions{RequireSignature: true}); err == nil {
				t.Fatalf("expected failure when flipping byte at %d", off)
			}
		}
	})

	t.Run("nonzero_reserved", func(t *testing.T) {
		b := append([]byte{}, orig...)
		b[120] = 1
		if _, err := Open(bytes.NewReader(b), OpenOptions{RequireSignature: true}); !errors.Is(err, ErrInvalidHeader) {
			t.Fatalf("want ErrInvalidHeader, got %v", err)
		}
	})

	t.Run("unknown_flags", func(t *testing.T) {
		b := append([]byte{}, orig...)
		b[7] = 0x02
		if _, err := Open(bytes.NewReader(b), OpenOptions{RequireSignature: true}); !errors.Is(err, ErrInvalidHeader) {
			t.Fatalf("want ErrInvalidHeader, got %v", err)
		}
	})

	t.Run("unsigned_with_gzip_flag", func(t *testing.T) {
		var ubuf bytes.Buffer
		_ = Pack(&ubuf, sampleManifest, sampleWASM, nil, false)
		b := ubuf.Bytes()
		b[7] = FlagGzipWASM
		if _, err := Open(bytes.NewReader(b), OpenOptions{RequireSignature: false}); !errors.Is(err, ErrInvalidHeader) {
			t.Fatalf("want ErrInvalidHeader, got %v", err)
		}
	})

	t.Run("gzip_bomb_size_mismatch", func(t *testing.T) {
		// Forge a signed-looking container? Even simpler: sign a gzip payload whose
		// declared wasm_uncomp_len is smaller than the actual decompressed stream.
		var gzBuf bytes.Buffer
		gz := gzip.NewWriter(&gzBuf)
		_, _ = gz.Write(append(append([]byte{}, sampleWASM...), make([]byte, 1024)...))
		_ = gz.Close()
		payload := gzBuf.Bytes()

		var hdr [HeaderSize]byte
		copy(hdr[0:4], magicBytes[:])
		binary.BigEndian.PutUint16(hdr[4:6], FormatVersion)
		hdr[6] = AlgEd25519ph
		hdr[7] = FlagGzipWASM
		copy(hdr[8:40], priv.Public().(ed25519.PublicKey))
		binary.BigEndian.PutUint32(hdr[104:108], uint32(len(sampleManifest)))
		binary.BigEndian.PutUint32(hdr[108:112], uint32(len(payload)))
		binary.BigEndian.PutUint32(hdr[112:116], uint32(len(sampleWASM))) // lied: smaller than actual
		digest := packageDigest(hdr, sampleManifest, payload)
		sig, err := priv.Sign(nil, digest, &ed25519.Options{Hash: crypto.SHA512, Context: PackageCtx})
		if err != nil {
			t.Fatal(err)
		}
		copy(hdr[40:104], sig)

		var pkg bytes.Buffer
		pkg.Write(hdr[:])
		pkg.Write(sampleManifest)
		pkg.Write(payload)
		if _, err := Open(&pkg, OpenOptions{RequireSignature: true}); !errors.Is(err, ErrInvalidHeader) {
			t.Fatalf("expected ErrInvalidHeader for gzip bomb, got %v", err)
		}
	})
}

func TestKeyEncryptionAndCatalog(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	enc, err := MarshalPrivateKey(priv, []byte("correct-horse-battery"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UnmarshalPrivateKey(enc, []byte("wrong-pass")); err == nil {
		t.Fatal("expected wrong passphrase to fail")
	}
	gotPriv, err := UnmarshalPrivateKey(enc, []byte("correct-horse-battery"))
	if err != nil {
		t.Fatalf("decrypt key: %v", err)
	}
	if !bytes.Equal(gotPriv.Public().(ed25519.PublicKey), pub) {
		t.Fatal("decrypted pubkey mismatch")
	}

	plain, err := MarshalPrivateKey(priv, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UnmarshalPrivateKey(plain, nil); err != nil {
		t.Fatalf("unencrypted key: %v", err)
	}

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	catBytes, err := SignCatalog(CatalogPayload{
		ID:        "community",
		Name:      "Community Plugins",
		Serial:    1,
		ExpiresAt: now.Add(24 * time.Hour),
		Plugins: []CatalogPlugin{
			{ID: "demo", Name: "Demo", Version: "1.0.0", Source: "owner/demo", PubKey: "ab"},
		},
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	vc, err := VerifyCatalog(catBytes, now)
	if err != nil || vc.Expired {
		t.Fatalf("VerifyCatalog valid: %v (expired=%v)", err, vc != nil && vc.Expired)
	}
	vcExp, err := VerifyCatalog(catBytes, now.Add(48*time.Hour))
	if !errors.Is(err, ErrCatalogExpired) || vcExp == nil || !vcExp.Expired {
		t.Fatalf("expected ErrCatalogExpired, got %v", err)
	}
	tampered := bytes.ReplaceAll(catBytes, []byte("1.0.0"), []byte("9.9.9"))
	if _, err := VerifyCatalog(tampered, now); !errors.Is(err, ErrCatalogSignature) {
		t.Fatalf("expected ErrCatalogSignature, got %v", err)
	}
}

func FuzzOpen(f *testing.F) {
	_, priv, _ := GenerateKey()
	var buf bytes.Buffer
	_ = Pack(&buf, sampleManifest, sampleWASM, priv, true)
	f.Add(buf.Bytes())

	var ubuf bytes.Buffer
	_ = Pack(&ubuf, sampleManifest, sampleWASM, nil, false)
	f.Add(ubuf.Bytes())

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Open(bytes.NewReader(data), OpenOptions{MaxPayloadBytes: 1 << 20, MaxUncompBytes: 2 << 20})
	})
}
