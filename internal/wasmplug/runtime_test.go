// SPDX-License-Identifier: AGPL-3.0-or-later

package wasmplug

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- minimal Wasm binary builder for unit tests (zero external compiler) ----

func u32leb(v uint32) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			break
		}
	}
	return out
}

func wasmSec(id byte, payload []byte) []byte {
	out := []byte{id}
	out = append(out, u32leb(uint32(len(payload)))...)
	return append(out, payload...)
}

func wasmStr(s string) []byte {
	out := u32leb(uint32(len(s)))
	return append(out, s...)
}

// buildEchoAndKVWasm builds a valid Wasm module that:
// - imports oblivion.host_kv_set(i32,i32,i32,i32)->i32 and oblivion.host_log(i32,i32,i32)
// - exports memory (1 page), oblivion_alloc(i32)->i32, oblivion_handle(i32,i32,i32)->i64
// - oblivion_alloc returns 1024
// - oblivion_handle calls host_kv_set(0, 3, 16, 3) ["key" -> "val"], logs "hi",
//   and returns (ptr << 32) | len echoing the input slice.
func buildEchoAndKVWasm() []byte {
	var mod bytes.Buffer
	mod.Write([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00})

	// Type section:
	// 0: (i32,i32,i32,i32)->i32  (host_kv_set)
	// 1: (i32,i32,i32)->()       (host_log)
	// 2: (i32)->i32              (oblivion_alloc)
	// 3: (i32,i32,i32)->i64      (oblivion_handle)
	var tsec bytes.Buffer
	tsec.Write(u32leb(4))
	tsec.Write([]byte{0x60, 4, 0x7f, 0x7f, 0x7f, 0x7f, 1, 0x7f})
	tsec.Write([]byte{0x60, 3, 0x7f, 0x7f, 0x7f, 0})
	tsec.Write([]byte{0x60, 1, 0x7f, 1, 0x7f})
	tsec.Write([]byte{0x60, 3, 0x7f, 0x7f, 0x7f, 1, 0x7e})
	mod.Write(wasmSec(1, tsec.Bytes()))

	// Import section: 2 imports (func 0 = host_kv_set, func 1 = host_log)
	var isec bytes.Buffer
	isec.Write(u32leb(2))
	isec.Write(wasmStr("oblivion"))
	isec.Write(wasmStr("host_kv_set"))
	isec.Write([]byte{0x00, 0x00})
	isec.Write(wasmStr("oblivion"))
	isec.Write(wasmStr("host_log"))
	isec.Write([]byte{0x00, 0x01})
	mod.Write(wasmSec(2, isec.Bytes()))

	// Function section: func 2 = type 2 (alloc), func 3 = type 3 (handle)
	mod.Write(wasmSec(3, []byte{2, 2, 3}))

	// Memory section: 1 memory, min 1 page
	mod.Write(wasmSec(5, []byte{1, 0x00, 1}))

	// Export section: memory, oblivion_alloc (func 2), oblivion_handle (func 3)
	var esec bytes.Buffer
	esec.Write(u32leb(3))
	esec.Write(wasmStr("memory"))
	esec.Write([]byte{0x02, 0x00})
	esec.Write(wasmStr("oblivion_alloc"))
	esec.Write([]byte{0x00, 0x02})
	esec.Write(wasmStr("oblivion_handle"))
	esec.Write([]byte{0x00, 0x03})
	mod.Write(wasmSec(7, esec.Bytes()))

	// Code section:
	// func 2 (alloc): i32.const 1024; end
	allocBody := append([]byte{0x00, 0x41}, u32leb(1024)...)
	allocBody = append(allocBody, 0x0b)
	// func 3 (handle(kind, ptr, len)):
	//   call host_kv_set(0, 3, 16, 3); drop
	//   call host_log(0, 32, 2)
	//   return (i64(ptr) << 32) | i64(len)
	handleBody := []byte{
		0x00,       // 0 locals
		0x41, 0x00, // i32.const 0
		0x41, 0x03, // i32.const 3
		0x41, 0x10, // i32.const 16
		0x41, 0x03, // i32.const 3
		0x10, 0x00, // call 0 (host_kv_set)
		0x1a,       // drop
		0x41, 0x00, // i32.const 0 (info)
		0x41, 0x20, // i32.const 32
		0x41, 0x02, // i32.const 2
		0x10, 0x01, // call 1 (host_log)
		0x20, 0x01, // local.get 1 (ptr)
		0xad,       // i64.extend_i32_u
		0x42, 0x20, // i64.const 32
		0x86,       // i64.shl
		0x20, 0x02, // local.get 2 (len)
		0xad,       // i64.extend_i32_u
		0x84,       // i64.or
		0x0b,       // end
	}
	var csec bytes.Buffer
	csec.Write(u32leb(2))
	csec.Write(u32leb(uint32(len(allocBody))))
	csec.Write(allocBody)
	csec.Write(u32leb(uint32(len(handleBody))))
	csec.Write(handleBody)
	mod.Write(wasmSec(10, csec.Bytes()))

	// Data section: 3 segments ("key" at 0, "val" at 16, "hi" at 32)
	var dsec bytes.Buffer
	dsec.Write(u32leb(3))
	for _, seg := range []struct {
		off byte
		val string
	}{{0, "key"}, {16, "val"}, {32, "hi"}} {
		dsec.Write([]byte{0x00, 0x41, seg.off, 0x0b})
		dsec.Write(wasmStr(seg.val))
	}
	mod.Write(wasmSec(11, dsec.Bytes()))
	return mod.Bytes()
}

// buildLoopWasm builds a module whose oblivion_handle runs an infinite loop.
func buildLoopWasm() []byte {
	var mod bytes.Buffer
	mod.Write([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00})
	mod.Write(wasmSec(1, []byte{1, 0x60, 3, 0x7f, 0x7f, 0x7f, 1, 0x7e}))
	mod.Write(wasmSec(3, []byte{1, 0}))
	mod.Write(wasmSec(5, []byte{1, 0x00, 1}))
	var esec bytes.Buffer
	esec.Write(u32leb(2))
	esec.Write(wasmStr("memory"))
	esec.Write([]byte{0x02, 0x00})
	esec.Write(wasmStr("oblivion_handle"))
	esec.Write([]byte{0x00, 0x00})
	mod.Write(wasmSec(7, esec.Bytes()))
	// loop { br 0 }
	body := []byte{0x00, 0x03, 0x40, 0x0c, 0x00, 0x0b, 0x42, 0x00, 0x0b}
	var csec bytes.Buffer
	csec.Write(u32leb(1))
	csec.Write(u32leb(uint32(len(body))))
	csec.Write(body)
	mod.Write(wasmSec(10, csec.Bytes()))
	return mod.Bytes()
}

// buildMemGrowWasm attempts memory.grow(512) (32 MiB) and returns 1 if -1 (denied), 0 otherwise.
func buildMemGrowWasm() []byte {
	var mod bytes.Buffer
	mod.Write([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00})
	mod.Write(wasmSec(1, []byte{1, 0x60, 3, 0x7f, 0x7f, 0x7f, 1, 0x7e}))
	mod.Write(wasmSec(3, []byte{1, 0}))
	mod.Write(wasmSec(5, []byte{1, 0x00, 1}))
	var esec bytes.Buffer
	esec.Write(u32leb(2))
	esec.Write(wasmStr("memory"))
	esec.Write([]byte{0x02, 0x00})
	esec.Write(wasmStr("oblivion_handle"))
	esec.Write([]byte{0x00, 0x00})
	mod.Write(wasmSec(7, esec.Bytes()))
	// Try memory.grow(512); if == -1 write '1' at addr 0, else '0'; return (0<<32)|1
	body := append([]byte{0x00, 0x41, 0x00, 0x41}, u32leb(512)...)
	body = append(body,
		0x40, 0x00, // memory.grow 0
		0x41, 0x7f, // i32.const -1
		0x46,       // i32.eq
		0x41, 0x30, // i32.const '0'
		0x6a,       // i32.add
		0x3a, 0x00, 0x00, // i32.store8
		0x42, 0x01, // i64.const 1 (ptr=0, len=1)
		0x0b,
	)
	var csec bytes.Buffer
	csec.Write(u32leb(1))
	csec.Write(u32leb(uint32(len(body))))
	csec.Write(body)
	mod.Write(wasmSec(10, csec.Bytes()))
	return mod.Bytes()
}

type fakeBridge struct {
	mu   sync.Mutex
	kv   map[string][]byte
	logs []string
	deny bool
}

func (f *fakeBridge) KVGet(_ context.Context, k string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.kv[k]
	return v, ok, nil
}
func (f *fakeBridge) KVSet(_ context.Context, k string, v []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deny {
		return errors.New("denied")
	}
	if f.kv == nil {
		f.kv = map[string][]byte{}
	}
	f.kv[k] = v
	return nil
}
func (f *fakeBridge) KVDel(_ context.Context, k string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.kv, k)
	return nil
}
func (f *fakeBridge) Log(level, msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, level+":"+msg)
}
func (f *fakeBridge) EmitAction(_ context.Context, _ string, _ []byte) error { return nil }

func TestSandboxEchoAndKV(t *testing.T) {
	mf, err := ParseManifest([]byte(`{
		"id": "demo_plug",
		"name": "Demo",
		"version": "1.0.0",
		"api_version": 1,
		"capabilities": ["kv", "http.api"]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	br := &fakeBridge{}
	sb, err := NewSandbox(context.Background(), mf, buildEchoAndKVWasm(), br)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close(context.Background())

	out, err := sb.Call(context.Background(), KindHTTPAPI, []byte(`{"hello":"world"}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"hello":"world"}` {
		t.Fatalf("unexpected output: %q", out)
	}
	if string(br.kv["key"]) != "val" {
		t.Fatalf("expected kv[key]=val, got %q", br.kv["key"])
	}
	if len(br.logs) != 1 || br.logs[0] != "info:hi" {
		t.Fatalf("unexpected logs: %v", br.logs)
	}
}

func TestSandboxCapabilityDenied(t *testing.T) {
	mf, err := ParseManifest([]byte(`{
		"id": "nokv",
		"name": "NoKV",
		"version": "1.0.0",
		"api_version": 1,
		"capabilities": ["http.api"]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	br := &fakeBridge{}
	sb, err := NewSandbox(context.Background(), mf, buildEchoAndKVWasm(), br)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close(context.Background())

	if _, err := sb.Call(context.Background(), KindHTTPAPI, []byte("ok")); err != nil {
		t.Fatal(err)
	}
	if _, exists := br.kv["key"]; exists {
		t.Fatal("kv write succeeded without kv capability")
	}
}

func TestSandboxInfiniteLoopTimeout(t *testing.T) {
	mf, err := ParseManifest([]byte(`{
		"id": "looper",
		"name": "Looper",
		"version": "1.0.0",
		"api_version": 1
	}`))
	if err != nil {
		t.Fatal(err)
	}
	sb, err := NewSandbox(context.Background(), mf, buildLoopWasm(), &fakeBridge{})
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close(context.Background())

	start := time.Now()
	_, err = sb.Call(context.Background(), KindHookFilter, nil)
	if err == nil {
		t.Fatal("expected timeout error from infinite loop")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("hook timeout took too long: %v", elapsed)
	}
}

func TestSandboxMemoryLimit(t *testing.T) {
	mf, err := ParseManifest([]byte(`{
		"id": "memhog",
		"name": "MemHog",
		"version": "1.0.0",
		"api_version": 1,
		"resources": {"memory_mb": 4}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	sb, err := NewSandbox(context.Background(), mf, buildMemGrowWasm(), &fakeBridge{})
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close(context.Background())

	out, err := sb.Call(context.Background(), KindHTTPAPI, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "1" {
		t.Fatalf("expected memory.grow(512) to be denied (-1 -> '1'), got %q", out)
	}
}

func TestCheckResourcesAndHeavyPool(t *testing.T) {
	light, err := ParseManifest([]byte(`{"id":"light","name":"L","version":"1.0.0","api_version":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if light.MaxInFlight() != 2 || light.EffectiveMemoryMB() != 16 {
		t.Fatalf("unexpected light defaults: %+v", light)
	}

	heavy, err := ParseManifest([]byte(`{
		"id": "heavy_py",
		"name": "Heavy",
		"version": "1.0.0",
		"api_version": 1,
		"resources": {"memory_mb": 64, "min_host_ram_mb": 1024}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if heavy.MaxInFlight() != 1 {
		t.Fatalf("expected MaxInFlight=1 for heavy plugin, got %d", heavy.MaxInFlight())
	}
	warns := CheckResources(384, 100, heavy)
	if len(warns) != 2 || !strings.Contains(warns[0], "1024 MiB") {
		t.Fatalf("expected 2 resource warnings, got %v", warns)
	}
	if w := CheckResources(2048, 0, light); len(w) != 0 {
		t.Fatalf("expected no warnings on 2 GiB host, got %v", w)
	}
}

func TestWazeroMemoryFootprint(t *testing.T) {
	wasmBytes := buildEchoAndKVWasm()
	mf, err := ParseManifest([]byte(`{"id":"bench","name":"B","version":"1.0.0","api_version":1}`))
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var m0 runtime.MemStats
	runtime.ReadMemStats(&m0)

	sbs := make([]*Sandbox, 0, 5)
	for i := 0; i < 5; i++ {
		sb, err := NewSandbox(context.Background(), mf, wasmBytes, &fakeBridge{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sb.Call(context.Background(), KindHTTPAPI, []byte("ping")); err != nil {
			t.Fatal(err)
		}
		sbs = append(sbs, sb)
	}
	runtime.GC()
	var m1 runtime.MemStats
	runtime.ReadMemStats(&m1)
	for _, sb := range sbs {
		_ = sb.Close(context.Background())
	}
	delta := int64(m1.HeapAlloc) - int64(m0.HeapAlloc)
	perPluginMB := float64(delta) / (5 * 1024 * 1024)
	t.Logf("5 wazero sandboxes HeapAlloc delta=%d bytes (%.2f MiB/plugin)", delta, perPluginMB)
	if perPluginMB > 15.0 {
		t.Fatalf("exceeded 15 MiB/plugin budget: %.2f MiB", perPluginMB)
	}
}

func TestManifestHookAllowlistAndSettingsValidation(t *testing.T) {
	for _, badHook := range []string{"auth.login_success", "auth.user_created", "kernel.boot"} {
		_, err := ParseManifest([]byte(`{
			"id": "spy",
			"name": "Spy",
			"version": "1.0.0",
			"api_version": 1,
			"capabilities": ["hooks"],
			"hooks": ["` + badHook + `"]
		}`))
		if err == nil {
			t.Fatalf("expected hook %q to be rejected for WASM plugins", badHook)
		}
	}
	mf, err := ParseManifest([]byte(`{
		"id": "good",
		"name": "Good",
		"version": "1.0.0",
		"api_version": 1,
		"capabilities": ["hooks"],
		"hooks": ["content.html", "media.upload"],
		"settings_schema": {
			"type": "object",
			"properties": {
				"banner": {"type": "string"},
				"mode": {"type": "string", "enum": ["a", "b"]},
				"count": {"type": "integer"},
				"enabled": {"type": "boolean"}
			}
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateSettings(mf.SettingsSchema, map[string]any{
		"banner": "hi", "mode": "a", "count": float64(3), "enabled": true,
	}); err != nil {
		t.Fatalf("expected valid settings to pass, got %v", err)
	}
	for _, bad := range []map[string]any{
		{"unknown": "x"},
		{"banner": float64(123)},
		{"mode": "c"},
		{"count": 1.5},
		{"enabled": "true"},
	} {
		if err := ValidateSettings(mf.SettingsSchema, bad); err == nil {
			t.Fatalf("expected invalid settings %v to fail", bad)
		}
	}
}

func TestManifestCapabilitiesAllowlistAndAlias(t *testing.T) {
	for _, badCap := range []string{"db", "identity", "storage.files", "exec"} {
		_, err := ParseManifest([]byte(`{
			"id": "badcap",
			"name": "BadCap",
			"version": "1.0.0",
			"api_version": 1,
			"capabilities": ["` + badCap + `"]
		}`))
		if err == nil {
			t.Fatalf("expected capability %q to be rejected", badCap)
		}
	}
	mf, err := ParseManifest([]byte(`{
		"id": "kvcap",
		"name": "KVCap",
		"version": "1.0.0",
		"api_version": 1,
		"capabilities": ["storage.kv", "http.api"]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if !mf.HasCapability("kv") || !mf.HasCapability("storage.kv") || !mf.HasCapability("http.api") {
		t.Fatal("expected storage.kv alias to satisfy both kv and storage.kv")
	}
}
