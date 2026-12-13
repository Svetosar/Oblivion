# C# (.NET WASI) Tier-2 WASM Plugin Template

> **Resource warning:** .NET WASI runtimes require ~64 MiB linear memory per instance (`MaxInFlight = 1`) and are intended for hosts with at least **1024 MiB RAM**. On 512 MB VPS hosts, prefer Tier-1 Go or Rust plugins.

## Build & Pack (.wpkg)

Build with .NET WASI (`dotnet publish -c Release -r wasi-wasm`), then package and sign as `.wpkg`:

```sh
oblivion plugin keygen -o author.key
oblivion plugin pack --manifest manifest.json --wasm bin/Release/net8.0/wasi-wasm/AppBundle/plugin.wasm --key author.key -o plugin.wpkg
oblivion plugin verify plugin.wpkg
```
