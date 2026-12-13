# Python Tier-2 WASM Plugin Template

> **Resource warning:** Python WASI runtimes require ~64 MiB linear memory per instance (`MaxInFlight = 1`) and are intended for hosts with at least **1024 MiB RAM**. On 512 MB VPS hosts, prefer Tier-1 Go or Rust plugins.

## Build & Pack (.wpkg)

Compile `plugin.py` into a WASI Preview 1 (`wasip1`) module exporting `memory`, `oblivion_alloc(size: i32) -> i32`, and `oblivion_handle(kind: i32, ptr: i32, len: i32) -> i64` (for example with `componentize-py` / `wasi-sdk` CPython wrapper), then package and sign it:

```sh
oblivion plugin keygen -o author.key
oblivion plugin pack --manifest manifest.json --wasm plugin.wasm --key author.key -o plugin.wpkg
oblivion plugin verify plugin.wpkg
```
