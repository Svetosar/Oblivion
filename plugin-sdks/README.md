# Oblivion WASM Plugin SDKs

Third-party plugins run inside a `wazero` sandbox using **WASI Preview 1 (`wasip1`)** and a minimal JSON ABI.

## Language Tiers

- **Tier 1 (Recommended, `<= 15 MiB` RAM):** **Rust** (`wasm32-wasip1`) and **Go** (TinyGo `-target=wasip1` or standard Go `GOOS=wasip1 GOARCH=wasm`).
- **Tier 2 (Best-effort / Heavy):** **C#** and **Python** are supported over the exact same ABI, but their runtimes consume more memory. Declare `"resources": { "memory_mb": 64, "min_host_ram_mb": 1024 }` in `manifest.json` so Oblivion warns operators on 512 MB VPS hosts and caps concurrency (`MaxInFlight = 1`).

## Guest Exports

A plugin `.wasm` module must export:
- `memory` — linear WebAssembly memory
- `oblivion_alloc(size: i32) -> i32` — allocates `size` bytes for host-to-guest input
- `oblivion_handle(kind: i32, ptr: i32, len: i32) -> i64` — processes input and returns `(out_ptr << 32) | out_len`
  - `kind`: `1` = HTTP API (`/api/v1/ext/<id>/...`), `2` = Public HTTP, `3` = Hook Action, `4` = Hook Filter

## Host Imports (module `"oblivion"`)

Every host function checks the plugin's declared `capabilities` in `manifest.json` (allowed WASM capabilities: `"storage.kv"` / alias `"kv"`, `"http.api"`, `"hooks"`):
- `host_log(level: i32, ptr: i32, len: i32)` — `0=info`, `1=warn`, `2=error`
- `host_kv_get(k_ptr, k_len, out_ptr, out_cap) -> i32` — requires `"storage.kv"` (`-2` denied, `-1` not found, `-4` buffer too small)
- `host_kv_set(k_ptr, k_len, v_ptr, v_len) -> i32` — requires `"storage.kv"` (`-2` denied, `-3` quota exceeded, `0` ok)
- `host_kv_del(k_ptr, k_len) -> i32` — requires `"storage.kv"`
- `host_emit_action(h_ptr, h_len, p_ptr, p_len) -> i32` — requires `"hooks"`, hook name must start with `"<plugin_id>."`

Plugin settings configured in the admin UI (via `settings_schema`) are stored in KV under key `"__settings"` as JSON.

## Packaging & Signing (`.wpkg` v1)

Package `manifest.json` and `plugin.wasm` into a self-signed `.wpkg` v1 container (zero external tools required):

```sh
oblivion plugin keygen -o author.key
oblivion plugin pack --manifest manifest.json --wasm plugin.wasm --key author.key -o plugin.wpkg
oblivion plugin verify plugin.wpkg
```

Starter templates:
- Tier 1: [go/](go/) and [rust/](rust/)
- Tier 2: [python/](python/) and [csharp/](csharp/)
