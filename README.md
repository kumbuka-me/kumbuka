<p align="center">
  <img src="web/src/kumbuka.svg" alt="Kumbuka" width="480" />
</p>

<p align="center">
  <strong>Keep your knowledge close.</strong><br />
  A small, self-hosted, Markdown-first wiki for documentation.
</p>

Kumbuka is a self-hosted knowledge platform backed by PostgreSQL. It provides a clean place for documentation, notes, and team knowledge while keeping your data under your control.

For installation, configuration, authentication, plugins, and administration, see the **[Kumbuka documentation](https://kumbuka.me/)**.

## PostgreSQL compatibility

- **Minimum required major version: PostgreSQL 17.** The baseline migration uses `transaction_timeout`, introduced in PostgreSQL 17; PostgreSQL 16 and older cannot initialize the current schema.
- **Recommended deployment version: PostgreSQL 18.** The supplied deployment and test configurations use this version.
- **Maximum tested major version: PostgreSQL 19 (provisional).** Compatibility checks on 2026-11-20 exercised PostgreSQL 17, 18, and 19. See the [installation requirements](https://kumbuka.me/installation/) for validation coverage and limitations.

There is no enforced maximum server version. Versions above the tested maximum have unverified compatibility. Use the latest maintenance release of your selected major version.

## Quick start

Start Kumbuka with Docker Compose:

```sh
docker compose -f deploy/compose.yaml up -d
```

Then open:

```text
http://localhost:8080
```

On a fresh database, Kumbuka will guide you through creating the first administrator.

Example Kubernetes manifests are available in [`deploy/kubernetes`](deploy/kubernetes).

You can also run the server directly:

```sh
kumbuka \
  --database-url 'postgres://USER:PASS@HOST:5432/kumbuka?sslmode=disable' \
  --listen-address 0.0.0.0:8080 \
  --public-url http://localhost:8080
```

## Configuration

Kumbuka can be configured using command-line flags or environment variables. Environment variables use the `KUMBUKA__` prefix.

| Flag                          | Environment variable                 | Default                 |
| ----------------------------- | ------------------------------------ | ----------------------- |
| `--listen-address`            | `KUMBUKA__LISTEN_ADDRESS`            | `127.0.0.1:8080`        |
| `--management-listen-address` | `KUMBUKA__MANAGEMENT_LISTEN_ADDRESS` | `127.0.0.1:8081`        |
| `--public-url`                | `KUMBUKA__PUBLIC_URL`                | `http://localhost:8080` |
| `--route-prefix`              | `KUMBUKA__ROUTE_PREFIX`              | empty                   |
| `--database-url`              | `KUMBUKA__DATABASE_URL`              | —                       |
| `--read-only`                 | `KUMBUKA__READ_ONLY`                 | `false`                 |
| `--trusted-proxy-cidrs`       | `KUMBUKA__TRUSTED_PROXY_CIDRS`       | empty                   |
| `--wasm-engine`               | `KUMBUKA__WASM_ENGINE`               | `compiler`              |
| `--enable-heap-profiling`     | `KUMBUKA__ENABLE_HEAP_PROFILING`     | `false`                 |

The management listener exposes `GET /healthz`, `GET /readyz`, and, unless disabled, `GET /metrics`. It is separate from the public application listener and is not mounted below `--route-prefix`.

When using proxy authentication, configure `--trusted-proxy-cidrs` with the CIDRs of the **immediate trusted ingress peers**. Requests from any other peer cannot authenticate through identity headers. Your ingress must strip client-supplied identity headers before setting its own. Without a trusted CIDR list, proxy authentication cannot be enabled; local and OIDC modes are unaffected. A sole `*` permits every valid immediate peer (never mix it with CIDRs). **Only use `*` when network policy prevents direct access except through the identity-verifying proxy.** A startup warning is logged for wildcard trust.

For all available settings and deployment options, see **[kumbuka.me](https://kumbuka.me/configuration/runtime/)**.

## Navigation order

Administrators reorder pages and synthetic folders using the Up/Down buttons in **Administration → Navigation**. Each action moves only within the item's sibling group; **Reset siblings** restores the default folder-first, case-insensitive title ordering for that group. The setting is shared by all users and applies to sidebar, topbar, tree navigation, and plugin subpage navigation.

The database stores sibling positions internally, but administrators do not manage numeric values. A reorder updates the entire sibling group in one transaction. Moving or renaming a page subtree also preserves ordering for its synthetic folders.

Standalone static sites configure their own page and section hierarchy using a MkDocs-style `nav:` tree in `kumbuka-site.yaml`. Filenames are relative to the Markdown source directory and include `.md`. Kumbuka and the CLI share navigation node types and presentation, but a standalone site does not read the live wiki database. Bundled and custom themes use `.yaml` files; legacy `.toml` theme files are rejected.

## WASM memory diagnostics (development)

The default `--wasm-engine=compiler` uses wazero's native-code compiler and shared compilation cache. To compare plugin startup and memory overhead with the interpreter, restart **the same database and plugin configuration** using either engine:

```sh
make run RUN_ARGS="--wasm-engine=compiler --enable-heap-profiling"
# Restart separately for the second measurement:
make run RUN_ARGS="--wasm-engine=interpreter --enable-heap-profiling"
```

Use `make ports` to find your dynamically allocated local management port. When heap profiling is enabled, only requests from the loopback interface can download `GET /debug/pprof/heap`; the endpoint is never added to the application listener, is not route-prefixed, and is off by default. **Heap profiles can contain sensitive application data**; do not expose the management listener through a public proxy.

```sh
curl -fsS 'http://127.0.0.1:<management-port>/debug/pprof/heap?gc=1' -o heap.pb.gz
go tool pprof -top -inuse_space heap.pb.gz
```

Compare post-startup RSS, Go heap usage, page-render latency, and plugin-call duration under equivalent workloads. `-inuse_space` estimates live Go allocations; neither this profile nor guest WASM linear-memory metrics directly measure wazero's native executable mappings. The interpreter is a diagnostic alternative and may be substantially slower; do not assume that it is suitable for production without benchmarking.

## Ecosystem

- [Kumbuka CLI](https://github.com/kumbuka-me/cli) — builds, Markdown mirrors, and plugin management
- [Plugin SDK](https://github.com/kumbuka-me/sdk) — build Go/WASI plugins for Kumbuka
- [Official plugins](https://github.com/kumbuka-me/plugins) — first-party Kumbuka plugins

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
