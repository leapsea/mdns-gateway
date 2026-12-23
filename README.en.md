# mDNS Gateway

[简体中文](README.md) | **English**

Memorable `.local` domains for LAN services, with HTTP, WebSocket, and SSH forwarding.

Manage sites, mDNS announcements, and OpenResty configuration through a web interface. Designed for home NAS setups, labs, and small office networks. Built with Go, SQLite, Vue 3, TypeScript, and Pinia.

[![Build and publish](https://github.com/leapsea/mdns-gateway/actions/workflows/release.yml/badge.svg)](https://github.com/leapsea/mdns-gateway/actions/workflows/release.yml)

[Quick start](#quick-start) · [Using sites](#using-sites) · [Configuration](#configuration) · [Accounts and data](#accounts-and-data) · [Troubleshooting](#troubleshooting) · [Development and releases](#development-and-releases) · [Project structure](#project-structure)

## Features

| Feature | Description |
| --- | --- |
| Domain access | Announce domains such as `media.local` on the LAN, pointing to the gateway |
| Protocol forwarding | Route HTTP / WebSocket by domain; forward SSH through dedicated listening ports |
| Site management | Add, edit, disable, and delete sites, with mDNS conflict indicators |
| Access shortcuts | Open domains from site cards; SSH cards provide client connection links |
| Public browsing | View sites and runtime status without signing in |
| Administrator authentication | TOTP login, one-time recovery codes, and IP blocking after authentication failures |
| Configuration publishing | Validate the complete OpenResty configuration before activation; retain or restore the previous configuration on failure |

## Quick start

### 1. Prepare the host

- A Linux host with Docker Engine and the Docker Compose plugin installed.
- The gateway and clients on the same local network link.
- Available TCP port 80, a management port, and UDP port 5353; SSH sites also require dedicated TCP ports.

Compose uses `network_mode: host`, so no `ports` mapping is required. See [Troubleshooting](#troubleshooting) for macOS Docker Desktop notes.

### 2. Download and configure

```sh
git clone https://github.com/leapsea/mdns-gateway.git
cd mdns-gateway
cp deploy/.env.example deploy/.env
ip -4 -br addr
```

Edit `deploy/.env` with the gateway's actual LAN IPv4 address and an unused management port:

```dotenv
GATEWAY_IPV4=192.168.50.30
GATEWAY_HTTP_PORT=8082
```

`GATEWAY_IPV4` must be the gateway host's address, not a Docker bridge address or the address of an upstream service.

### 3. Start the service

```sh
docker compose -f deploy/compose.yml up --build -d --wait
curl --noproxy '*' http://127.0.0.1:8082/health
```

Open `http://<gateway-ip>:8082/` in a browser. On the first visit, click **登录** (Sign in) in the upper-right corner to create an administrator and bind an authenticator. Save the one-time recovery codes displayed after setup.

The default Compose configuration builds the image from source and stores data in `deploy/data/`. To view service logs:

```sh
docker compose -f deploy/compose.yml logs -f --tail=50
```

## Using sites

After signing in, click **添加站点** (Add site) and enter a name, domain, protocol, and upstream host and port.

| Protocol | Example configuration | Client access |
| --- | --- | --- |
| HTTP | `media.local` → `192.168.50.21:2030` | Open `http://media.local/` in a browser |
| WebSocket | `socket.local` → `192.168.50.22:3000` | Connect an application to `ws://socket.local/`; the card opens the HTTP entry point |
| SSH | `shell.local:2222` → `192.168.50.23:22` | `ssh -p 2222 user@shell.local` |

- Domains use the format `<name>.local` and resolve to the gateway's LAN IPv4 address.
- HTTP / WebSocket share TCP port 80 on the gateway and support generated or custom OpenResty configuration.
- Generated HTTP configuration supports protocol upgrades (WebSocket), removes the upload size limit, and streams request bodies. The WebSocket protocol additionally extends the read timeout to one hour.
- SSH supports generated configuration only. Its listening port must not conflict with TCP port 80, the management port, or another enabled site's listening port. The upstream SSH service handles authentication and host keys.
- Click the body of an enabled site card to access it. HTTP / WebSocket open in a new tab; SSH uses an `ssh://` link and requires a configured system handler. Disabled sites have no access link.

## Configuration

### Compose settings

| Variable | Default | Description |
| --- | --- | --- |
| `GATEWAY_IPV4` | Empty | Actual LAN IPv4 address used by mDNS; set explicitly on hosts with multiple interfaces |
| `GATEWAY_HTTP_PORT` | `8082` | Management UI and API port, also used by the Compose health check |

### Application environment variables

These are application defaults. Compose sets `GATEWAY_LISTEN` to `:<GATEWAY_HTTP_PORT>`; add other overrides to the service's `environment` section.

| Variable | Application default | Description |
| --- | --- | --- |
| `GATEWAY_LISTEN` | `:8080` | Management UI and API listening address |
| `GATEWAY_DATA_DIR` | `/data` | Data directory |
| `GATEWAY_OPENRESTY_BIN` | `openresty` | OpenResty executable |
| `GATEWAY_IPV4` | Empty | IPv4 address of the mDNS interface |
| `GATEWAY_SESSION_TTL_SECONDS` | `43200` | Session lifetime in seconds; 12 hours by default |
| `GATEWAY_MDNS_PROBE_SECONDS` | `2` | mDNS conflict probe timeout in seconds |
| `GATEWAY_OPENRESTY_STOP_SECONDS` | `10` | Maximum wait, in seconds, for the previous OpenResty process to exit when restarting from the status page |

### Network ports

| Port | Purpose |
| --- | --- |
| TCP 80 | HTTP / WebSocket proxy |
| TCP 8082 | Default Compose management port; configurable |
| UDP 5353 | mDNS multicast; queries from ephemeral ports (such as the Android system resolver) receive unicast responses |
| Per-site TCP port | SSH forwarding |

## Accounts and data

### Access permissions

Visitors can read site names, domains, upstream addresses, and runtime status. Signing in enables site management and account information. The backend checks sessions for all writes and full site configuration reads; public lists exclude custom configuration content.

Sessions are stored in memory and expire when the service restarts. Signing out or session expiration returns the interface to read-only browsing.

### Authenticator recovery

If the authenticator is unavailable, use a one-time recovery code in the sign-in dialog. Successful verification proceeds directly to binding a new authenticator and generates new recovery codes.

If no recovery code is available, reset the account's authenticator through the CLI. Replace `admin` with the actual username:

```sh
docker compose -f deploy/compose.yml exec mdns-gateway user reset-2fa admin
```

After confirmation, the old TOTP and existing sessions become invalid. Open the sign-in dialog and enter the username to start binding again.

**After a CLI reset, binding requires only the username.** Anyone who knows it and can reach the management interface can initiate binding. Perform the reset on a trusted network and complete binding immediately.

### Backups and security boundaries

- The data volume contains `gateway.db`, `master.key`, and configuration releases under `openresty/`.
- Back up the database and `master.key` together. Existing encrypted TOTP secrets cannot be recovered if the key is lost.
- Every two authentication failures advance the IP block level: 10, 30, 60, 120, and 240 minutes, then doubling up to seven days. Successful login does not clear the history; seven days without a new failure resets it.
- HTTPS, certificate management, and global rate limiting are not included. Deploy the management interface on a trusted LAN.
- Only the current database schema is supported; old schemas are not migrated automatically. An incompatible database prevents startup. To reinitialize, stop the service and move the old database and its WAL / SHM files aside.
- Multiple gateway instances must not share the same data volume.

## Troubleshooting

### The service is healthy, but `.local` access fails

From the project root on the gateway host, inspect the container, upstream connectivity, and domain routing. Replace the example with an actual site:

```sh
sh scripts/diagnose-network.sh media.local http://192.168.50.21:2030/
```

Then check access from a client:

```sh
curl --noproxy '*' http://media.local/
```

If proxy requests succeed when domain resolution is bypassed, but client resolution fails, check:

1. The `mdns interface selected` startup log identifies the correct LAN interface and IPv4 address.
2. The firewall allows UDP 5353, TCP 80, the management port, and the required SSH ports.
3. No VLAN, guest Wi-Fi, or AP isolation separates the gateway and client; crossing subnets requires additional mDNS forwarding infrastructure.
4. The client's system resolver supports mDNS, especially on Linux clients.

A successful health check on the host does not establish that other LAN clients can resolve domains or access the proxy.

### The management interface is unreachable on macOS Docker Desktop

Enable **Enable host networking** under Docker Desktop **Settings → Resources → Network**, apply the setting, and restart. To reach other LAN hosts from containers, Docker Desktop also needs the macOS **Local Network** permission.

Validate full mDNS multicast behavior on the target Linux Docker host and actual clients. Management interface access through Docker Desktop does not replace LAN validation.

## Development and releases

### Local checks

Source checks require Go 1.25, Node.js 22, and npm; image checks require Docker. Dependencies must be downloadable on the first run. Run these commands from the project root:

| Command | Purpose |
| --- | --- |
| `sh scripts/check-local.sh` | Go formatting, `go vet`, Go tests, and frontend build |
| `sh build/build-local-image.sh` | Build the local `mdns-gateway:local` image |
| `sh scripts/check-container.sh` | Build the image and check container startup, health endpoints, and OpenResty configuration |

Container checks use host networking and TCP port 8080 by default. Validate LAN resolution, real upstream forwarding, and client connections separately on the target network.

### GitHub Actions

The release image path is `ghcr.io/leapsea/mdns-gateway`, with support for `linux/amd64` and `linux/arm64`.

| Trigger | Behavior |
| --- | --- |
| Pull request | Check source, frontend, and image build; no publication |
| Push to `main` | Publish `latest` and `sha-<full-commit-SHA>` after verification |
| Push a `v*` tag | Publish version and SHA tags; stable tags without `-` also update `latest` |
| Manual run | Update `latest` when selecting `main`; other branches publish only a SHA tag |

The release workflow checks source code, builds both architectures, and runs container checks for each. Only after all checks pass does it push the same tested image. Publishing is serialized and uses GitHub Actions build caching.

Publishing uses the repository's `GITHUB_TOKEN`; only the publish job receives `packages: write`. Actions must be enabled, and the job needs write access to the target GHCR package. Anonymous pulls require a Public package.

### Deploy a published image

In `deploy/compose.yml`, set `image` to `ghcr.io/leapsea/mdns-gateway:latest` and remove the `build` field. Then run:

```sh
docker compose -f deploy/compose.yml pull
docker compose -f deploy/compose.yml up -d --wait
```

Publishing a new image does not automatically update running containers.

## Project structure

```text
backend/
├── cmd/mdns-gateway/    Entry point, CLI, and embedded frontend
└── internal/
    ├── api/            HTTP routing, authentication, and response format
    ├── auth/           TOTP, recovery codes, sessions, and IP blocking
    ├── config/         Environment configuration
    ├── database/       SQLite schema and initialization
    ├── mdns/           Announcements, responses, and conflict detection
    ├── openresty/      Configuration generation, validation, activation, and rollback
    └── sites/          Site model and operation orchestration
web/                    Vue 3 management interface
build/                  Local image build entry point
deploy/                 Compose and environment examples
scripts/                Source, container, and network checks
docs/                   Architecture documentation
```

Site changes flow through `API → Site Service → SQLite / mDNS / OpenResty`. Saving generates a complete candidate configuration, validates it with `openresty -t`, then atomically switches and reloads it. Validation failure retains the existing configuration; reload failure restores the previous release.

Startup loads the published configuration. The latest five releases are retained by default, with the current and previous releases protected. See the [architecture document](docs/ARCHITECTURE.md) (Chinese) for implementation details.
