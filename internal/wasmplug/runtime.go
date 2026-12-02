// SPDX-License-Identifier: AGPL-3.0-or-later

package wasmplug

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

const (
	ABIRevision = 1

	KindHTTPAPI    uint32 = 1
	KindHTTPPublic uint32 = 2
	KindHookAction uint32 = 3
	KindHookFilter uint32 = 4

	MaxKVKeys       = 256
	MaxKVTotalBytes = 1 << 20
	MaxKVValueBytes = 64 << 10
	MaxOutputBytes  = 4 << 20

	DefaultHookTimeout = 200 * time.Millisecond
	DefaultHTTPTimeout = 5 * time.Second
)

var (
	ErrBusy  = errors.New("wasm plugin busy")
	ErrQuota = errors.New("wasm kv quota exceeded")
)

// HostBridge connects a sandboxed WASM plugin to the kernel's capability-gated services.
type HostBridge interface {
	KVGet(ctx context.Context, key string) ([]byte, bool, error)
	KVSet(ctx context.Context, key string, val []byte) error
	KVDel(ctx context.Context, key string) error
	Log(level, msg string)
	EmitAction(ctx context.Context, hook string, payload []byte) error
}

// Sandbox holds a compiled WASM module and executes calls in isolated linear
// memory with bounded concurrency, memory pages, and execution timeouts.
type Sandbox struct {
	manifest Manifest
	bridge   HostBridge
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	sem      chan struct{}
}

// NewSandbox compiles wasmBytes inside a capability-gated wazero runtime.
func NewSandbox(ctx context.Context, m Manifest, wasmBytes []byte, bridge HostBridge) (*Sandbox, error) {
	pages := uint32(m.EffectiveMemoryMB() * 16) // 1 page = 64 KiB
	cfg := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(pages)
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)

	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(context.Background())
		return nil, fmt.Errorf("wasi init: %w", err)
	}

	sb := &Sandbox{
		manifest: m,
		bridge:   bridge,
		rt:       rt,
		sem:      make(chan struct{}, m.MaxInFlight()),
	}
	if err := sb.instantiateHostModule(ctx); err != nil {
		_ = rt.Close(context.Background())
		return nil, fmt.Errorf("host module: %w", err)
	}
	compiled, err := rt.CompileModule(ctx, wasmBytes)
	if err != nil {
		_ = rt.Close(context.Background())
		return nil, fmt.Errorf("compile wasm: %w", err)
	}
	sb.compiled = compiled
	return sb, nil
}

func (s *Sandbox) instantiateHostModule(ctx context.Context) error {
	_, err := s.rt.NewHostModuleBuilder("oblivion").
		NewFunctionBuilder().
		WithFunc(func(_ context.Context, mod api.Module, level, ptr, length uint32) {
			if s.bridge == nil || length > 8192 {
				return
			}
			b, ok := mod.Memory().Read(ptr, length)
			if !ok {
				return
			}
			lvl := "info"
			switch level {
			case 1:
				lvl = "warn"
			case 2:
				lvl = "error"
			}
			s.bridge.Log(lvl, string(b))
		}).
		Export("host_log").
		NewFunctionBuilder().
		WithFunc(func(ctx context.Context, mod api.Module, kPtr, kLen, outPtr, outCap uint32) int32 {
			if !s.manifest.HasCapability("kv") || s.bridge == nil {
				return -2
			}
			if kLen == 0 || kLen > 256 {
				return -1
			}
			kb, ok := mod.Memory().Read(kPtr, kLen)
			if !ok {
				return -1
			}
			val, found, err := s.bridge.KVGet(ctx, string(kb))
			if err != nil {
				return -1
			}
			if !found {
				return -1
			}
			if len(val) > int(outCap) {
				return -4
			}
			if len(val) > 0 && !mod.Memory().Write(outPtr, val) {
				return -4
			}
			return int32(len(val))
		}).
		Export("host_kv_get").
		NewFunctionBuilder().
		WithFunc(func(ctx context.Context, mod api.Module, kPtr, kLen, vPtr, vLen uint32) int32 {
			if !s.manifest.HasCapability("kv") || s.bridge == nil {
				return -2
			}
			if kLen == 0 || kLen > 256 || vLen > MaxKVValueBytes {
				return -3
			}
			kb, ok := mod.Memory().Read(kPtr, kLen)
			if !ok {
				return -1
			}
			var vb []byte
			if vLen > 0 {
				vb, ok = mod.Memory().Read(vPtr, vLen)
				if !ok {
					return -1
				}
			}
			if err := s.bridge.KVSet(ctx, string(kb), append([]byte(nil), vb...)); err != nil {
				if errors.Is(err, ErrQuota) {
					return -3
				}
				return -1
			}
			return 0
		}).
		Export("host_kv_set").
		NewFunctionBuilder().
		WithFunc(func(ctx context.Context, mod api.Module, kPtr, kLen uint32) int32 {
			if !s.manifest.HasCapability("kv") || s.bridge == nil {
				return -2
			}
			if kLen == 0 || kLen > 256 {
				return -1
			}
			kb, ok := mod.Memory().Read(kPtr, kLen)
			if !ok {
				return -1
			}
			if err := s.bridge.KVDel(ctx, string(kb)); err != nil {
				return -1
			}
			return 0
		}).
		Export("host_kv_del").
		NewFunctionBuilder().
		WithFunc(func(ctx context.Context, mod api.Module, hPtr, hLen, pPtr, pLen uint32) int32 {
			if !s.manifest.HasCapability("hooks") || s.bridge == nil {
				return -2
			}
			if hLen == 0 || hLen > 128 || pLen > MaxKVValueBytes {
				return -1
			}
			hb, ok := mod.Memory().Read(hPtr, hLen)
			if !ok {
				return -1
			}
			hook := string(hb)
			if !strings.HasPrefix(hook, s.manifest.ID+".") {
				return -2
			}
			var pb []byte
			if pLen > 0 {
				pb, ok = mod.Memory().Read(pPtr, pLen)
				if !ok {
					return -1
				}
			}
			if err := s.bridge.EmitAction(ctx, hook, append([]byte(nil), pb...)); err != nil {
				return -1
			}
			return 0
		}).
		Export("host_emit_action").
		Instantiate(ctx)
	return err
}

// Call executes oblivion_handle(kind, ptr, len) in a fresh isolated module instance.
func (s *Sandbox) Call(ctx context.Context, kind uint32, input []byte) ([]byte, error) {
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		return nil, ErrBusy
	}

	timeout := DefaultHTTPTimeout
	if kind == KindHookAction || kind == KindHookFilter {
		timeout = DefaultHookTimeout
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	mod, err := s.rt.InstantiateModule(ctx, s.compiled, wazero.NewModuleConfig().WithName(""))
	if err != nil {
		return nil, fmt.Errorf("instantiate: %w", err)
	}
	defer func() { _ = mod.Close(context.Background()) }()

	var inPtr uint32
	if len(input) > 0 {
		alloc := mod.ExportedFunction("oblivion_alloc")
		if alloc == nil {
			return nil, errors.New("wasm module missing oblivion_alloc export")
		}
		res, err := alloc.Call(ctx, uint64(len(input)))
		if err != nil {
			return nil, fmt.Errorf("oblivion_alloc: %w", err)
		}
		inPtr = uint32(res[0])
		if !mod.Memory().Write(inPtr, input) {
			return nil, errors.New("oblivion_alloc returned out-of-bounds pointer")
		}
	}

	handle := mod.ExportedFunction("oblivion_handle")
	if handle == nil {
		return nil, errors.New("wasm module missing oblivion_handle export")
	}
	out, err := handle.Call(ctx, uint64(kind), uint64(inPtr), uint64(len(input)))
	if err != nil {
		return nil, fmt.Errorf("oblivion_handle: %w", err)
	}
	packed := out[0]
	outPtr := uint32(packed >> 32)
	outLen := uint32(packed)
	if outLen == 0 {
		return nil, nil
	}
	if outLen > MaxOutputBytes {
		return nil, fmt.Errorf("wasm output %d exceeds limit %d", outLen, MaxOutputBytes)
	}
	b, ok := mod.Memory().Read(outPtr, outLen)
	if !ok {
		return nil, errors.New("oblivion_handle returned out-of-bounds slice")
	}
	return append([]byte(nil), b...), nil
}

// Manifest returns the plugin's validated manifest.
func (s *Sandbox) Manifest() Manifest { return s.manifest }

// Close releases the underlying wazero runtime.
func (s *Sandbox) Close(ctx context.Context) error {
	return s.rt.Close(ctx)
}
