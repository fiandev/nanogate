# @fiandev/nanogate

NanoGate — one MCP endpoint for all your MCP servers, with a tiny RAM footprint.

## Run with npx (no install)

```sh
npx -y @fiandev/nanogate --help
npx -y @fiandev/nanogate -config nanogate.yaml
```

On first run the package downloads the matching prebuilt binary for your
OS/CPU from the [GitHub Release](https://github.com/fiandev/nanogate/releases)
of the same version and verifies its SHA-256 checksum.

Supported: Linux x86_64 / ARM64, macOS Intel / Apple Silicon, Windows x86_64 / ARM64.

## Install globally

```sh
npm install -g @fiandev/nanogate
nanogate --help
```

## Configure

Copy the example config and edit your servers:

```sh
curl -L -o nanogate.yaml https://raw.githubusercontent.com/fiandev/nanogate/master/configs/default.yaml.example
```

```yaml
gateway:
  northbound_protocol: stdio
  optimization:
    idle_timeout_seconds: 300

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
```

Full docs: https://github.com/fiandev/nanogate
