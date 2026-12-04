//go:build wasip1

// Minimal Tier-1 Go/TinyGo WASM plugin template for Oblivion CMS.
// Build (TinyGo): tinygo build -o plugin.wasm -target=wasip1 main.go
// Build (Go):     GOOS=wasip1 GOARCH=wasm go build -o plugin.wasm main.go

package main

import "unsafe"

//go:wasmimport oblivion host_log
func hostLog(level uint32, ptr uint32, length uint32)

var outBuf []byte

//export oblivion_alloc
func oblivion_alloc(size uint32) uint32 {
	if size == 0 {
		return 0
	}
	buf := make([]byte, size)
	outBuf = buf
	return uint32(uintptr(unsafe.Pointer(&buf[0])))
}

//export oblivion_handle
func oblivion_handle(kind uint32, ptr uint32, length uint32) uint64 {
	msg := []byte("hello from go plugin")
	hostLog(0, uint32(uintptr(unsafe.Pointer(&msg[0]))), uint32(len(msg)))

	if kind == 1 {
		resp := []byte(`{"status":200,"body":{"ok":true,"lang":"go"}}`)
		outBuf = resp
		p := uint32(uintptr(unsafe.Pointer(&outBuf[0])))
		return (uint64(p) << 32) | uint64(len(outBuf))
	}
	return (uint64(ptr) << 32) | uint64(length)
}

func main() {}
