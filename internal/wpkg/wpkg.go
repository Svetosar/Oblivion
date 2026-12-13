// SPDX-License-Identifier: AGPL-3.0-or-later

// Package wpkg implements the canonical, self-signed single-file .wpkg v1
// container format and signed catalog envelope for WASM plugins.
//
// Security properties:
//   - Fixed 128-byte big-endian header, no filesystem paths or central directory.
//   - Strict verify-before-parse: Ed25519ph (SHA-512, context "wpkg-v1") is
//     verified before manifest JSON decoding or gzip decompression.
//   - Unsigned packages cannot use gzip compression (decompressor never touches
//     unverified bytes) and are rejected when RequireSignature is true.
//   - Exact stream length check (any trailing byte fails closed).
package wpkg

import (
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	// HeaderSize is the fixed size of the .wpkg v1 binary header.
	HeaderSize = 128

	// FormatVersion is the supported .wpkg container version.
	FormatVersion uint16 = 1

	AlgUnsigned   uint8 = 0
	AlgEd25519ph  uint8 = 1
	FlagGzipWASM  uint8 = 0x01
	MaxManifest   int   = 64 << 10         // 64 KiB
	DefaultMaxMB  int   = 32               // 32 MiB default server payload limit
	MaxPayloadCap int   = 128 << 20        // 128 MiB hard format payload cap
	MaxUncompWASM int   = 128 << 20        // 128 MiB uncompressed WASM cap
	PackageCtx          = "wpkg-v1"        // Ed25519ph domain separation
	CatalogCtx          = "wpkg-catalog-v1"
)

var (
	magicBytes = [4]byte{'W', 'P', 'K', 'G'}
	wasmMagic  = [4]byte{0x00, 'a', 's', 'm'}

	ErrInvalidHeader  = errors.New("wpkg: invalid header")
	ErrUnsupportedAlg = errors.New("wpkg: unsupported signature algorithm")
	ErrUnsigned       = errors.New("wpkg: unsigned package rejected")
	ErrBadSignature   = errors.New("wpkg: invalid signature")
	ErrTrailingData   = errors.New("wpkg: unexpected trailing bytes")
	ErrTooLarge       = errors.New("wpkg: payload exceeds size limit")
	ErrInvalidWASM    = errors.New("wpkg: payload is not a valid WASM module")
)

// OpenOptions controls validation limits and signature policy when opening a .wpkg.
type OpenOptions struct {
	MaxPayloadBytes  int64 // max compressed/raw WASM payload; <= 0 defaults to 32 MiB
	MaxUncompBytes   int64 // max uncompressed WASM; <= 0 defaults to 64 MiB
	RequireSignature bool  // reject AlgUnsigned if true (mandatory for network installs)
}

// Package is a verified, unpacked .wpkg v1 plugin container.
type Package struct {
	Version       uint16
	Alg           uint8
	Flags         uint8
	Signed        bool
	PubKeyHex     string // empty when unsigned
	ContentSHA256 string // SHA-256 of canonical (manifest_len || manifest || uncompressed_wasm)
	FileSHA256    string // SHA-256 of the entire .wpkg stream
	ManifestRaw   []byte
	WASM          []byte
}

// Pack writes a .wpkg v1 package to w. If priv is nil, the package is marked
// unsigned and compression is disabled (compress is ignored).
func Pack(w io.Writer, manifest, wasm []byte, priv ed25519.PrivateKey, compress bool) error {
	if len(manifest) == 0 || len(manifest) > MaxManifest {
		return fmt.Errorf("wpkg: manifest length %d out of range (1..%d)", len(manifest), MaxManifest)
	}
	if len(wasm) < 8 || len(wasm) > MaxUncompWASM || !bytes.Equal(wasm[:4], wasmMagic[:]) {
		return ErrInvalidWASM
	}

	var alg uint8
	var flags uint8
	var pub [32]byte
	if len(priv) > 0 {
		if len(priv) != ed25519.PrivateKeySize {
			return errors.New("wpkg: invalid ed25519 private key size")
		}
		alg = AlgEd25519ph
		copy(pub[:], priv.Public().(ed25519.PublicKey))
	} else {
		compress = false
	}

	payload := wasm
	if compress {
		flags |= FlagGzipWASM
		var buf bytes.Buffer
		gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err != nil {
			return err
		}
		// Zero out metadata for deterministic builds and privacy.
		gz.ModTime = time.Time{}
		gz.OS = 255
		gz.Name = ""
		gz.Comment = ""
		gz.Extra = nil
		if _, err := gz.Write(wasm); err != nil {
			_ = gz.Close()
			return err
		}
		if err := gz.Close(); err != nil {
			return err
		}
		payload = buf.Bytes()
	}

	if len(payload) > MaxPayloadCap {
		return ErrTooLarge
	}

	var hdr [HeaderSize]byte
	copy(hdr[0:4], magicBytes[:])
	binary.BigEndian.PutUint16(hdr[4:6], FormatVersion)
	hdr[6] = alg
	hdr[7] = flags
	copy(hdr[8:40], pub[:])
	// hdr[40:104] is signature (zeroed for signing input / unsigned)
	binary.BigEndian.PutUint32(hdr[104:108], uint32(len(manifest)))
	binary.BigEndian.PutUint32(hdr[108:112], uint32(len(payload)))
	binary.BigEndian.PutUint32(hdr[112:116], uint32(len(wasm)))
	// hdr[116:128] reserved = 0

	if alg == AlgEd25519ph {
		digest := packageDigest(hdr, manifest, payload)
		sig, err := priv.Sign(nil, digest, &ed25519.Options{
			Hash:    crypto.SHA512,
			Context: PackageCtx,
		})
		if err != nil {
			return err
		}
		copy(hdr[40:104], sig)
	}

	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.Write(manifest); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// Open reads, validates, verifies signature (if signed), and unpacks a .wpkg v1 stream.
func Open(r io.Reader, opts OpenOptions) (*Package, error) {
	maxPayload := opts.MaxPayloadBytes
	if maxPayload <= 0 {
		maxPayload = int64(DefaultMaxMB) << 20
	}
	maxUncomp := opts.MaxUncompBytes
	if maxUncomp <= 0 {
		maxUncomp = int64(MaxUncompWASM)
	}

	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, fmt.Errorf("%w: short header: %v", ErrInvalidHeader, err)
	}
	if !bytes.Equal(hdr[0:4], magicBytes[:]) {
		return nil, fmt.Errorf("%w: bad magic", ErrInvalidHeader)
	}
	ver := binary.BigEndian.Uint16(hdr[4:6])
	if ver != FormatVersion {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrInvalidHeader, ver)
	}
	alg := hdr[6]
	flags := hdr[7]
	if flags & ^FlagGzipWASM != 0 {
		return nil, fmt.Errorf("%w: unknown flags 0x%02x", ErrInvalidHeader, flags)
	}
	for _, b := range hdr[116:128] {
		if b != 0 {
			return nil, fmt.Errorf("%w: non-zero reserved bytes", ErrInvalidHeader)
		}
	}

	switch alg {
	case AlgUnsigned:
		if opts.RequireSignature {
			return nil, ErrUnsigned
		}
		if flags&FlagGzipWASM != 0 {
			return nil, fmt.Errorf("%w: unsigned package cannot use gzip", ErrInvalidHeader)
		}
		if !allZero(hdr[8:40]) || !allZero(hdr[40:104]) {
			return nil, fmt.Errorf("%w: unsigned package must have zero pubkey and signature", ErrInvalidHeader)
		}
	case AlgEd25519ph:
		if allZero(hdr[8:40]) {
			return nil, fmt.Errorf("%w: empty pubkey", ErrInvalidHeader)
		}
	default:
		return nil, fmt.Errorf("%w: %d", ErrUnsupportedAlg, alg)
	}

	manifestLen := binary.BigEndian.Uint32(hdr[104:108])
	wasmLen := binary.BigEndian.Uint32(hdr[108:112])
	uncompLen := binary.BigEndian.Uint32(hdr[112:116])

	if manifestLen == 0 || int(manifestLen) > MaxManifest {
		return nil, fmt.Errorf("%w: manifest_len %d out of range", ErrInvalidHeader, manifestLen)
	}
	if wasmLen < 8 || int64(wasmLen) > maxPayload {
		return nil, fmt.Errorf("%w: wasm_len %d out of range", ErrTooLarge, wasmLen)
	}
	if uncompLen < 8 || int64(uncompLen) > maxUncomp {
		return nil, fmt.Errorf("%w: wasm_uncomp_len %d out of range", ErrTooLarge, uncompLen)
	}
	if flags&FlagGzipWASM == 0 && uncompLen != wasmLen {
		return nil, fmt.Errorf("%w: uncompressed length mismatch", ErrInvalidHeader)
	}

	manifest := make([]byte, manifestLen)
	if _, err := io.ReadFull(r, manifest); err != nil {
		return nil, fmt.Errorf("%w: truncated manifest: %v", ErrInvalidHeader, err)
	}
	payload := make([]byte, wasmLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, fmt.Errorf("%w: truncated payload: %v", ErrInvalidHeader, err)
	}

	// Reject any trailing bytes (prevents polyglots / appended payloads).
	var extra [1]byte
	if n, err := r.Read(extra[:]); n > 0 || (err != nil && !errors.Is(err, io.EOF)) {
		return nil, ErrTrailingData
	}

	// Verify signature BEFORE decompressing or parsing manifest.
	var pubHex string
	if alg == AlgEd25519ph {
		digest := packageDigest(hdr, manifest, payload)
		if err := ed25519.VerifyWithOptions(hdr[8:40], digest, hdr[40:104], &ed25519.Options{
			Hash:    crypto.SHA512,
			Context: PackageCtx,
		}); err != nil {
			return nil, ErrBadSignature
		}
		pubHex = hex.EncodeToString(hdr[8:40])
	}

	wasm := payload
	if flags&FlagGzipWASM != 0 {
		gz, err := gzip.NewReader(bytes.NewReader(payload))
		if err != nil {
			return nil, fmt.Errorf("wpkg: gzip header: %w", err)
		}
		decompressed, err := io.ReadAll(io.LimitReader(gz, int64(uncompLen)+1))
		_ = gz.Close()
		if err != nil {
			return nil, fmt.Errorf("wpkg: gzip read: %w", err)
		}
		if len(decompressed) != int(uncompLen) {
			return nil, fmt.Errorf("%w: decompressed size %d != header %d", ErrInvalidHeader, len(decompressed), uncompLen)
		}
		wasm = decompressed
	}

	if len(wasm) < 8 || !bytes.Equal(wasm[:4], wasmMagic[:]) {
		return nil, ErrInvalidWASM
	}

	fileH := sha256.New()
	fileH.Write(hdr[:])
	fileH.Write(manifest)
	fileH.Write(payload)

	contentH := sha256.New()
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], manifestLen)
	contentH.Write(lenBuf[:])
	contentH.Write(manifest)
	contentH.Write(wasm)

	return &Package{
		Version:       ver,
		Alg:           alg,
		Flags:         flags,
		Signed:        alg != AlgUnsigned,
		PubKeyHex:     pubHex,
		ContentSHA256: hex.EncodeToString(contentH.Sum(nil)),
		FileSHA256:    hex.EncodeToString(fileH.Sum(nil)),
		ManifestRaw:   manifest,
		WASM:          wasm,
	}, nil
}

func packageDigest(hdr [HeaderSize]byte, manifest, payload []byte) []byte {
	h := sha512.New()
	h.Write(hdr[0:40])
	h.Write(hdr[104:128])
	h.Write(manifest)
	h.Write(payload)
	return h.Sum(nil)
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
