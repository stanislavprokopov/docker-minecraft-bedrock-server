[![Docker Pulls](https://img.shields.io/docker/pulls/itzg/minecraft-bedrock-server.svg)](https://hub.docker.com/r/itzg/minecraft-bedrock-server/)
[![GitHub Issues](https://img.shields.io/github/issues-raw/itzg/docker-minecraft-bedrock-server.svg)](https://github.com/itzg/docker-minecraft-bedrock-server/issues)
[![Build](https://github.com/itzg/docker-minecraft-bedrock-server/workflows/CI/badge.svg)](https://github.com/itzg/docker-minecraft-bedrock-server/actions?query=workflow%3ACI)
[![Discord](https://img.shields.io/discord/660567679458869252?label=Discord&logo=discord)](https://discord.gg/ScbTrAw)
[![](https://img.shields.io/badge/Donate-Buy%20me%20a%20coffee-orange.svg)](https://www.buymeacoffee.com/itzg)

## Quickstart

Bedrock Dedicated Server (BDS) version 1.26.50 and later uses the newer NetherNet transport by default.
Clients connect to TCP port 19132 first. Then each client uses a UDP port for gameplay.

The following starts a server on a LAN. Replace `192.168.1.10` with the IP address of the Docker host.
Alternatively, you can use `<public_ip>` in place of the IP address to resolve to your public IP at startup.
With BDS versions before 1.26.70, put the address in `SERVER_UDP_PORTS` instead: `SERVER_UDP_PORTS="192.168.1.10:19140-19155:19140-19155"`.

```bash
docker run -d -it -e EULA=TRUE \
  -e SERVER_PUBLIC_IP="192.168.1.10" -e SERVER_UDP_PORTS="19140-19155" \
  -p 19132:19132/tcp -p 19140-19155:19140-19155/udp \
  -v mc-bedrock-data:/data itzg/minecraft-bedrock-server
```

For more information, see [NetherNet](#nethernet).

> **NOTE**: if you plan on running a server for a longer amount of time it is highly recommended using a management layer such as [Docker Compose](#deploying-with-docker-compose) or [Kubernetes](#deploying-with-kubernetes) to allow for incremental reconfiguration and image upgrades.

## Upgrading to the latest Bedrock server version

With the `VERSION` variable set to "LATEST", which is the default, then the Bedrock server can be upgraded by restarting the container. At every startup, the container checks for the latest version and upgrades, if needed.

The latest preview version can be requested by setting `VERSION` to "PREVIEW".

**NOTE** the Bedrock server software is not bundled into this image. Instead, it is downloaded/upgraded from Mojang only during container startup. As such, releases of this image are independent of releases of Mojang's software. 

## Image tags

All image tags can be located in [Docker Hub](https://hub.docker.com/r/itzg/minecraft-bedrock-server/tags) or [GitHub Container Registry](https://github.com/itzg/docker-minecraft-bedrock-server/pkgs/container/minecraft-bedrock-server).

| Tag      |                                                       |
|----------|-------------------------------------------------------|
| `latest` | includes the latest features merged to primary branch |
| `#.#.#`  | a specific release of the image                       |
| `stable` | points to the newest image release                    |

> [!NOTE]
> For example:
> - `itzg/minecraft-bedrock-server:latest`
> - `itzg/minecraft-bedrock-server` 
> - `itzg/minecraft-bedrock-server:2026.4.1`
> - `itzg/minecraft-bedrock-server:stable`

## Looking for a Java Edition Server

For Minecraft Java Edition you'll need to use this image instead:

[itzg/minecraft-server](https://hub.docker.com/r/itzg/minecraft-server)

## Environment Variables

### Container Specific

- `EULA` (no default) : must be set to `TRUE` to
  accept the [Minecraft End User License Agreement](https://minecraft.net/terms)
- `VERSION` (default is `LATEST`) : can be set to a specific server version or the following special values can be used:
  - `LATEST` : determines the latest (non-preview) version and can be used to auto-upgrade on container start
  - `PREVIEW` : determines the latest preview version and will auto-upgrade
  - `EXISTING`: use existing bedrock server executable in `/data`. Must be named either `bedrock_server-{version}` or just `bedrock_server`
  - otherwise any specific server version can be provided. If it is a preview version, also set `PREVIEW` to "true"
- `UID` (default derived from `/data` owner) : can be set to a specific user ID to run the
  bedrock server process
- `GID` (default derived from `/data` owner) : can be set to a specific group ID to run the
  bedrock server process
- `TZ` (no default): can be set to a specific timezone like `America/New_York`. This will set the timezone for the Docker container and therefore their logs. Addtionally, if you want to sync the time with the host, you can mount the `/etc/localtime` file from the host to the container like `/etc/localtime:/etc/localtime:ro`.
- `PACKAGE_BACKUP_KEEP` (`2`) : how many package backups to keep
- `ENABLE_SSH`
- `DIRECT_DOWNLOAD_URL` (no default): This environment variable can be used to provide a **direct download URL** for the Minecraft Bedrock server `.zip` file. When set, this URL will be used instead of attempting to automatically look up the download link from `minecraft.net`. This is particularly useful for CI/CD environments or when the automatic version lookup is temporarily broken due to website changes. Ensure the URL points directly to the `bedrock-server-VERSION.zip` file.
- `DOWNLOAD_PROGRESS` (default is `false`) : When set to `true`, displays a progress bar during the Bedrock server download instead of running silently.
- `ENABLE_SSH` (default is `false`) : Enable remote console over SSH on 2222 (or `REMOTE_CONSOLE_BIND_ADDRESS` if provided) if this environment variable is set to `true`.
- `REMOTE_CONSOLE_BIND_ADDRESS` (default is :2222) : Set the address to bind to for SSH remote console.
- `ENABLE_BDS_V6BIND_FIX` (default is `false`) : allows `SERVER_PORT` and `SERVER_PORT_V6` to be set to the same port when using the older RakNet protocol. See [IPv6 same-port fix](#ipv6-same-port-fix). Enabling it should mitigate connectivity issues in dual-stack setups using RakNet.
- `MC_PACK` (no default): Path inside the container to a single archive file (e.g. `.mcpack`, `.mcworld`, `.mctemplate`, `.mcaddon`, or any zip) or to a directory with the same layout. At startup the archive is unpacked (or the directory is read): top-level `behavior_packs/` is merged into `behavior_packs/`, top-level `resource_packs/` into `resource_packs/`, and all other content (when `level.dat` is present) into `worlds/{LEVEL_NAME}`. For `.mcaddon` archives, which use root-level `data/` (behavior) and `resources/` (resource) folders instead of `behavior_packs/` and `resource_packs/`, these are detected and installed automatically using the pack UUID from each manifest as the folder name.
- `FORCE_WORLD_COPY` (default `false`): When `MC_PACK` contains a world (`level.dat`), set to `true` to remove and replace the existing `worlds/{LEVEL_NAME}` on every startup; otherwise the world is copied only when it does not exist.
- `FORCE_PACK_COPY` (default `false`): When `MC_PACK` contains `behavior_packs/` or `resource_packs/`, set to `true` to remove and replace existing pack folders with the same name on every startup; otherwise each pack is copied only when it does not already exist.
- `STOP_SERVER_ANNOUNCE_DELAY` (no default — disabled): opt into a graceful shutdown announcement. When set to a positive whole number of seconds, a heads-up line is written to the server console on container stop (`SIGTERM`); after that many seconds the server is sent `stop` (the usual clean-save shutdown). Unset or `0` keeps the previous behavior of stopping immediately. A second `SIGTERM` skips the remaining wait. Keep the value shorter than the container's stop grace period (e.g. `docker stop -t`, ECS `stopTimeout`, or an EC2 Spot interruption's ~2‑minute window) so the world save isn't cut short by `SIGKILL`.
- `STOP_SERVER_ANNOUNCE` (default `say Server shutting down in %delay% seconds`): the console line written as the announcement when `STOP_SERVER_ANNOUNCE_DELAY` is active. The `%delay%` token is replaced with the delay's whole-second value. Any server command works (e.g. a `say` or `tellraw`).
- `ENABLE_UPNP` (default `false`): forward the server's ports on the LAN router with UPnP while the container runs. See [UPnP port forwarding](#upnp-port-forwarding).
- `UPNP_URL` (no default): root description URL of the router, for example `http://192.168.1.1:5000/rootDesc.xml`. Skips discovery; needed with a Docker bridge network.
- `UPNP_INTERNAL_IP` (default: detected): LAN address that the router forwards to. With a Docker bridge network, set it to the Docker host's LAN address.
- `UPNP_LEASE` (default `3600`): lease of each forward in seconds. Forwards are renewed at half this interval, so they expire on their own if the container is killed. `0` requests permanent forwards.
- `UPNP_DESCRIPTION` (default `minecraft-bedrock <container hostname>`): description shown in the router's forwarding table.
- `UPNP_REQUIRED` (default `false`): when `true`, the container exits if no port can be forwarded. Otherwise it logs a warning and starts the server.
- `ENABLE_MDNS` (default `false`): publish the server's name as `<name>.local` on the local network through the host's Avahi daemon. See [Local network name (mDNS)](#local-network-name-mdns).
- `MDNS_NAME` (default: the server name): names to publish, separated by commas. `My Server` becomes `my-server.local`.
- `MDNS_IP` (default: detected): IPv4 address that the names point to. With a Docker bridge network, set it to the Docker host's LAN address.
- `MDNS_REQUIRED` (default `false`): when `true`, the container exits if the name cannot be published. Otherwise it logs a warning and starts the server.
- `ENABLE_WEB_UI` (default `false`): start a web dashboard to see the server status, send commands, change game rules, edit files and install add-ons. See [Web UI](#web-ui).
- `WEB_UI_PORT` (default `8080`): port of the web UI.
- `WEB_UI_PASSWORD` (default: generated): password of the web UI. When not set, a password is generated, saved to `/data/.web-ui-password` and logged at the first start.
- `WEB_UI_MAX_UPLOAD_MB` (default `512`): largest upload, in MiB.
- `WEB_UI_UPDATE_CHECK_HOURS` (default `6`): how often the web UI checks for a newer server version. `0` turns the check off.


### Server Properties

The following environment variables will set the equivalent property in `server.properties`, where each [is described here](https://minecraft.wiki/w/Server.properties#Option_keys).
Typically, each property is configured instead by the UPPER_SNAKE_CASE equivalent.

- `SERVER_NAME`
- `GAMEMODE`
- `FORCE_GAMEMODE`
- `DIFFICULTY`
- `ALLOW_CHEATS`
- `MAX_PLAYERS`
- `ONLINE_MODE`
- `WHITE_LIST`
- `ALLOW_LIST`
- `SERVER_PORT`
- `SERVER_PORT_V6`
- `SERVER_IP`
- `SERVER_UDP_PORTS`
- `SERVER_PUBLIC_IP`
- `TRANSPORT`
- `ENABLE_LAN_VISIBILITY`
- `VIEW_DISTANCE`
- `TICK_DISTANCE`
- `PLAYER_IDLE_TIMEOUT`
- `MAX_THREADS`
- `LEVEL_NAME`
- `LEVEL_SEED`
- `LEVEL_TYPE`
- `DEFAULT_PLAYER_PERMISSION_LEVEL`
- `TEXTUREPACK_REQUIRED`
- `CONTENT_LOG_FILE_ENABLED`
- `CONTENT_LOG_LEVEL`
- `CONTENT_LOG_CONSOLE_OUTPUT_ENABLED`
- `COMPRESSION_THRESHOLD`
- `COMPRESSION_ALGORITHM`
- `SERVER_AUTHORITATIVE_MOVEMENT`
- `PLAYER_POSITION_ACCEPTANCE_THRESHOLD`
- `PLAYER_MOVEMENT_SCORE_THRESHOLD`
- `PLAYER_MOVEMENT_ACTION_DIRECTION_THRESHOLD`
- `PLAYER_MOVEMENT_DISTANCE_THRESHOLD`
- `PLAYER_MOVEMENT_DURATION_THRESHOLD_IN_MS`
- `CORRECT_PLAYER_MOVEMENT`
- `SERVER_AUTHORITATIVE_BLOCK_BREAKING`
- `SERVER_AUTHORITATIVE_BLOCK_BREAKING_PICK_RANGE_SCALAR`
- `CHAT_RESTRICTION`
- `DISABLE_PLAYER_INTERACTION`
- `CLIENT_SIDE_CHUNK_GENERATION_ENABLED`
- `BLOCK_NETWORK_IDS_ARE_HASHES`
- `DISABLE_PERSONA`
- `DISABLE_CUSTOM_SKINS`
- `SERVER_BUILD_RADIUS_RATIO`
- `ALLOW_OUTBOUND_SCRIPT_DEBUGGING`
- `ALLOW_INBOUND_SCRIPT_DEBUGGING`
- `FORCE_INBOUND_DEBUG_PORT`
- `SCRIPT_DEBUGGER_AUTO_ATTACH`
- `SCRIPT_DEBUGGER_AUTO_ATTACH_CONNECT_ADDRESS`
- `SCRIPT_WATCHDOG_ENABLE`
- `SCRIPT_WATCHDOG_ENABLE_EXCEPTION_HANDLING`
- `SCRIPT_WATCHDOG_ENABLE_SHUTDOWN`
- `SCRIPT_WATCHDOG_HANG_EXCEPTION`
- `SCRIPT_WATCHDOG_HANG_THRESHOLD`
- `SCRIPT_WATCHDOG_SPIKE_THRESHOLD`
- `SCRIPT_WATCHDOG_SLOW_THRESHOLD`
- `SCRIPT_WATCHDOG_MEMORY_WARNING`
- `SCRIPT_WATCHDOG_MEMORY_LIMIT`
- `OP_PERMISSION_LEVEL`
- `EMIT_SERVER_TELEMETRY`
- `MSA_GAMERTAGS_ONLY`
- `ITEM_TRANSACTION_LOGGING_ENABLED`
- `VARIABLES`

For example, to configure a flat, creative server instead of the default use:

```bash
docker run -d -it --name bds-flat-creative \
  -e EULA=TRUE -e LEVEL_TYPE=flat -e GAMEMODE=creative \
  -e SERVER_PUBLIC_IP="192.168.1.10" -e SERVER_UDP_PORTS="19140-19155" \
  -p 19132:19132/tcp -p 19140-19155:19140-19155/udp itzg/minecraft-bedrock-server
```

## Exposed Ports

- **TCP** 19132 : NetherNet signaling for IPv4 and IPv6 clients, set by `SERVER_PORT`
- **UDP** range : NetherNet gameplay, set by `SERVER_UDP_PORTS`. The image does not set a default range. Publish the range that you set.
- **UDP** 19132 and 19133 : only for `TRANSPORT=raknet`, set by `SERVER_PORT` (IPv4) and `SERVER_PORT_V6` (IPv6)

## NetherNet

BDS 1.26.50 and later sets `transport=nethernet` in `server.properties` by default.
NetherNet is a WebRTC-based transport.
For the BDS documentation, see the "Transport" section of `bedrock_server_how_to.html` in the `/data` volume.
For the signaling protocol, see the Mojang [NetherNet onboarding guide](https://mojang.github.io/bedrock-protocol-docs/guides/nether-net-onboarding-guide/).

With NetherNet, BDS uses these ports:

- **TCP `SERVER_PORT`** (default 19132): an HTTP signaling handshake. BDS uses one dual-stack socket for IPv4 and IPv6. `SERVER_PORT_V6` has no effect.
- **UDP gameplay ports**: BDS uses one UDP port for each client connection. By default, BDS uses a port from the ephemeral range of the operating system. Set `SERVER_UDP_PORTS` to use a fixed range.
- **UDP 7551**: LAN discovery. Discovery uses broadcast packets, thus it works only on the same subnet.

BDS does not listen on UDP port 19132. If a client sends UDP packets to port 19132, the server does not reply.

`TRANSPORT`, `SERVER_UDP_PORTS`, `SERVER_PUBLIC_IP`, and `SERVER_IP` are mapped into `server.properties` the same way as the other keys on this list.

### Set the UDP port range

During the handshake, BDS sends the client a list of addresses and UDP ports. The client must be able to reach one of these addresses.

- With `network_mode: host`, BDS sends the addresses of the host. Set only the port range, for example `SERVER_UDP_PORTS: "19140-19155"`.
- With a Docker bridge network, rootless networking or NAT, BDS can send addresses that the client cannot reach. Set the address that clients use in `SERVER_PUBLIC_IP` and only the range in `SERVER_UDP_PORTS`, for example `SERVER_PUBLIC_IP: "192.168.1.10"` and `SERVER_UDP_PORTS: "19140-19155"`.
- BDS 1.26.70 and later add `server-public-ip` and log a warning for an IP prefix in `SERVER_UDP_PORTS` (`"192.168.1.10:19140-19155:19140-19155"`). Older versions only understand the prefix.
- IMPORTANT: to access over the internet you need to use the public ip in `SERVER_PUBLIC_IP`, and forward all the ports.

LAN discovery (the server appearing in the Friends tab) needs the client's broadcasts on UDP 7551 to reach BDS. With `network_mode: host` on Linux they do. With a bridge network, publish `7551:7551/udp`; whether broadcasts are passed on depends on the Docker setup, and Docker Desktop and other macOS or Windows VMs may not pass them. Joining with the address and port works without discovery.

Use an IPv4 or IPv6 literal, not a hostname.

Use a range with at least one port for each player (`max-players`, default 10).
Publish the TCP port and the full UDP range.
For an example, see [examples/nethernet/compose.yml](examples/nethernet/compose.yml).

### Using placeholder for public IP

Set `SERVER_PUBLIC_IP` to one of the following placeholders to have the container resolve your public IP at startup using https://www.ipify.org/. They also work in place of the IP prefix in `SERVER_UDP_PORTS`, for BDS versions before 1.26.70:
- `<public_ip>` : resolves to either IPv4 or IPv6, whichever is resolved by the universal lookup 
- `<public_ipv4>` : resolves to IPv4 only
- `<public_ipv6>` : resolves to IPv6 only
- `<upnp_ip>` : the external IPv4 address that the LAN router reports over UPnP. No outside service is used. See [UPnP port forwarding](#upnp-port-forwarding).

### From Mojang's docs regarding SERVER_UDP_PORTS

```
Configures UDP client transport ports.
This property is ignored when `transport=raknet`.
If not set, UDP ports are allocated from the operating system's ephemeral port range.
Two modes are supported:
  1. Single UDP port shared by all clients.
  2. UDP port range, where client connections are distributed across a range of ports but will reuse ports if the range is exhausted.
Both modes support either the same local and public port values or a public:local mapping. Ranges on each side of `:` must be the same length.
Optionally, specify the public IP address using IP:public:local (IPv4) or [IPv6]:public:local (IPv6).
Both port values are required with an IP prefix, even when they are the same.
Examples:
  server-udp-ports=19489                   (Single UDP port shared by all clients, local and public values are the same)
  server-udp-ports=29489:19489             (Single UDP port shared by all clients, public port:29489 must map to local port:19489)
  server-udp-ports=19400-19500             (UDP port range, local and public values are the same)
  server-udp-ports=21200-21300:19400-19500 (UDP port range, public port range: 21200-21300 must map to local port range: 19400-19500)
  server-udp-ports=12.19.20.18:19489:19489 (Single UDP port with public IP, 12.19.20.18:19489 must map to the server's local UDP port 19489)
  server-udp-ports=[2001:db8::2021:26:03]:21200-21300:19400-19500
                                           (UDP port range with public IP, [2001:db8::2021:26:03]:21200-21300 must map to the server's local UDP ports 19400-19500)
```

### Firewall

On the host firewall and on all network firewalls between the clients and the server, allow these inbound connections:

- TCP `SERVER_PORT` (default 19132)
- The UDP range in `SERVER_UDP_PORTS`
- UDP 7551, only if you use LAN discovery on the same subnet

### Test the connection

The container health check connects to the server through the loopback interface.
Thus a "healthy" status does not show that clients can connect through the firewall.
To do a test, run this command on a different computer:

```bash
curl http://<server-ip>:19132/v1/join
```

The server sends its name, version and number of players as JSON.

### Allowlist is on by default

Recent BDS versions set `allow-list=true` by default.
If the list is empty, the server refuses all players with the message "You're not invited to play on this server".
Add players with `ALLOW_LIST_USERS` (see [Allowlist](#allowlist)), or set `ALLOW_LIST=false`.

### RakNet

To use the earlier UDP transport, set `TRANSPORT=raknet`.
BDS then listens on UDP `SERVER_PORT` (IPv4, default 19132) and UDP `SERVER_PORT_V6` (IPv6, default 19133).
Publish both ports, for example `-p 19132:19132/udp -p 19133:19133/udp`.
BDS 1.26.51 logs an error that NetherNet is the only supported transport.

> **NOTE**: Aternos reports that Minecraft 26.60 removes RakNet. Refer to [NetherNet protocol (Minecraft: Bedrock Edition)](https://support.aternos.org/hc/en-us/articles/39155890785053-NetherNet-protocol-Minecraft-Bedrock-Edition).

## UPnP port forwarding

With `ENABLE_UPNP=true`, the container asks the LAN router to forward the server's ports with UPnP IGD, so players on the internet can connect without manual port forwarding.

- With NetherNet, it forwards TCP `SERVER_PORT` and every UDP port of `SERVER_UDP_PORTS`, including `public:local` mappings. Set `SERVER_UDP_PORTS` to a fixed range; without one, BDS uses random UDP ports that cannot be forwarded in advance.
- With `TRANSPORT=raknet`, it forwards UDP `SERVER_PORT`. `SERVER_PORT_V6` is not forwarded, because IPv6 is not NATed.
- The forwards are renewed every `UPNP_LEASE / 2` seconds and removed when the server stops. If the container is killed, they expire after `UPNP_LEASE` seconds.
- Forwards left by an earlier container that used the same `/data` volume are removed at startup.

```yaml
services:
  bds:
    image: itzg/minecraft-bedrock-server
    network_mode: host
    environment:
      EULA: "TRUE"
      ENABLE_UPNP: "true"
      SERVER_PUBLIC_IP: "<upnp_ip>"
      SERVER_UDP_PORTS: "19140-19155"
    stop_grace_period: 30s
    volumes:
      - data:/data
    stdin_open: true
    tty: true
volumes:
  data:
```

For the full example, see [examples/docker-compose-upnp.yml](examples/docker-compose-upnp.yml).

### Docker networking

The router is found with SSDP multicast, which does not leave a Docker bridge network.

| Network | Setup |
|---|---|
| `network_mode: host` | Works without further settings. Recommended. |
| macvlan or ipvlan | Works without further settings. The container's own LAN address is forwarded. |
| Default bridge with `ports:` | Set `UPNP_URL` to the router's root description URL and `UPNP_INTERNAL_IP` to the Docker host's LAN address. Publish each port with the same number on the host and in the container. |
| Rootless Docker, Docker Desktop on macOS or Windows | Not supported, because the container is not on the LAN. |

To find the root description URL, run `docker run --rm --network host --entrypoint upnp-ports itzg/minecraft-bedrock-server list` on the Docker host, or look for the `desc:` line in the output of `upnpc -s`.

### Limitations

- UPnP must be enabled on the router. Many routers have it off by default.
- If the router's external address is a private or carrier-grade NAT address (`10.x`, `172.16-31.x`, `192.168.x`, `100.64-127.x`), the container logs a warning. Your ISP or a second router is in front of yours, and UPnP alone cannot make the server reachable from the internet.
- Many routers only accept forwards to the address that sends the request (UPnP error 606). With a bridge network this works, because Docker sends the request from the host's address, which must match `UPNP_INTERNAL_IP`.
- If a port is already forwarded to a different device, the router refuses it (UPnP error 718). The container logs a warning for that port and forwards the others.
- If the router's external address changes, the container logs a warning. Restart the container so that `<upnp_ip>` is resolved again.
- Removing the forwards happens after the world is saved. Keep the container's stop grace period (`stop_grace_period`, `docker stop -t`) long enough for both.

To list the forwards on the router from a running container, run `docker exec <container> upnp-ports list`.

## Local network name (mDNS)

With `ENABLE_MDNS=true`, the container publishes a name such as `family-server.local` on the local network with mDNS, pointing to the Docker host.
Other computers on the network can then use that name instead of the IP address, for example `curl http://family-server.local:19132/v1/join`, or to reach other web services on the same machine.

The name comes from `SERVER_NAME` (or `server-name` in `server.properties`), converted to a valid host name: `§aFamily Server!` becomes `family-server.local`, `Café` becomes `cafe.local`.
Set `MDNS_NAME` to choose the name, or several comma separated names.

The container does not answer mDNS queries itself. It registers the name with the Avahi daemon of the host through the host's D-Bus socket, and Avahi answers. Avahi removes the name as soon as the container stops, even when it is killed.
If Avahi restarts, the container publishes the name again.

```yaml
services:
  bds:
    image: itzg/minecraft-bedrock-server
    network_mode: host
    environment:
      EULA: "TRUE"
      SERVER_NAME: "Family Server"
      ENABLE_MDNS: "true"
    volumes:
      - data:/data
      - /var/run/dbus/system_bus_socket:/var/run/dbus/system_bus_socket
    # only on Ubuntu, where the default AppArmor profile blocks D-Bus
    security_opt:
      - apparmor=unconfined
    stdin_open: true
    tty: true
volumes:
  data:
```

For the full example, see [examples/docker-compose-mdns.yml](examples/docker-compose-mdns.yml).

### Requirements

- Avahi running on the Docker host. Most Linux distributions, Raspberry Pi OS, Synology DSM and TrueNAS include it. Otherwise install it, for example `sudo apt install avahi-daemon`.
- The host's D-Bus socket mounted at `/var/run/dbus/system_bus_socket`.
- The user that runs the server must exist on the host. The server runs as the owner of `/data` (or `UID`), and the host's D-Bus refuses user IDs that are not in the host's user list. Check with `getent passwd <uid>` on the host.
- Docker Desktop on macOS and Windows is not supported, because it has no host Avahi to talk to.

With `network_mode: host` or macvlan, the address is detected from the interface with the default route.
With a Docker bridge network, D-Bus still works, but set `MDNS_IP` to the Docker host's LAN address; otherwise the name points to the container's internal address.

### Client support

The container publishes an address record (`name.local` → IPv4 address) rather than an alias (CNAME), because Windows does not follow mDNS aliases.

| Client | Support |
|---|---|
| macOS, iPhone, iPad | Yes |
| Windows 10 and 11 | Yes, for names with two parts such as `family-server.local` |
| Linux with nss-mdns (most desktops) | Yes, for names with two parts. Longer names such as `mc.home.local` need `/etc/mdns.allow` |
| Android 12 and later | Yes, in most apps and browsers |

### Name conflicts

At startup the container looks up each name. If another device, or the host itself, already uses the name with a different address, the container logs an error and does not publish it. Set `MDNS_NAME` to a different name.
Use a different name for each server on the network.

## Web UI

With `ENABLE_WEB_UI=true`, the container serves a web dashboard on port 8080 (`WEB_UI_PORT`):

- **Dashboard**: state, version, world, game mode, difficulty, players online, CPU and memory of the server process, load average, addresses, mDNS names and UPnP forwards. It refreshes every 5 seconds.
- **Console**: the server output since the container started, updated live, a command line, and buttons for common commands such as time, weather and difficulty.
- **Game rules**: every game rule of the running world, changed with a switch or a field.
- **Files**: browse, edit, upload, download and delete files in `/data`. Text files up to 2 MiB can be edited.
- **Add-ons**: upload `.mcaddon`, `.mcpack` or `.zip` files. Behavior packs are extracted to `development_behavior_packs`, resource packs to `development_resource_packs`, and both are enabled in the world's `world_behavior_packs.json` and `world_resource_packs.json`. Packs with the same UUID are replaced, so uploading a new version updates a pack. Packs can be enabled, disabled and deleted. The page also shows the packs that the server loaded or rejected at its last start.
- **World**: switch the world's experiments, such as "Beta APIs" for add-ons that use beta script APIs, and view and change the values in the world's `level.dat`. The list of experiments is read from the installed server, so it follows server updates. Game drops of earlier years are listed separately because they have most likely been released.
- **Worlds**: upload an `.mcworld` or a `.zip` of a world folder, either to replace the current world or as another folder in `worlds/`. A replacement is swapped in when the server restarts, and the replaced world is moved to `/data/world-backups/`. The server plays the folder named by `LEVEL_NAME`, so another folder is used only after `LEVEL_NAME` is changed. Any world can be downloaded as an `.mcworld`; the world the server is playing is copied with `save hold` / `save resume`, so players stay connected. Worlds that are not in use can be deleted.
- **Update notice**: the dashboard shows when a newer server version is available, checked every 6 hours with the same download index the container uses at startup. With `VERSION` set to `LATEST` or `PREVIEW`, **Update now** stops the server and runs the container's setup again, which downloads and starts the new version without restarting the container; with a fixed version, the notice says which `VERSION` to set.
- **Restart server**: a button on the dashboard and the add-ons and world pages stops the server and starts it again inside the container, without restarting the container.

```yaml
services:
  bds:
    image: itzg/minecraft-bedrock-server
    environment:
      EULA: "TRUE"
      ENABLE_WEB_UI: "true"
      WEB_UI_PASSWORD: "change me"
      SERVER_PUBLIC_IP: "192.168.1.10"
      SERVER_UDP_PORTS: "19140-19155"
    ports:
      - "19132:19132/tcp"
      - "19140-19155:19140-19155/udp"
      - "8080:8080/tcp"
    volumes:
      - data:/data
    stdin_open: true
    tty: true
volumes:
  data:
```

Then open `http://<docker-host>:8080`. With [mDNS](#local-network-name-mdns) enabled, the dashboard links to `http://<name>.local:8080`.

For the full example, see [examples/docker-compose-web-ui.yml](examples/docker-compose-web-ui.yml).

How it works:

- The web UI runs as the same user as the server, next to it in the container.
- The server output is also written to `/data/logs/console.log`. The log of the previous container start is kept as `console.log.1`.
- Commands are written to the server's console input, like [`send-command`](#executing-server-commands). Responses are read from the output, so a command that prints nothing shows no response.
- New and changed packs, and most changes to files such as `server.properties`, take effect when the server starts again. Use **Restart server** to apply them. Game rules apply immediately.
- Packs that use beta script APIs need the "Beta APIs" experiment in the world; the add-on page warns about these.
- The server rewrites `level.dat` while it runs, so changes to experiments and other `level.dat` values are queued in `/data/.level-dat-edits.json` and written to `level.dat` just before the server starts again. The previous file is kept as `level.dat.bak`. Queued changes can be discarded until then.
- A world that has used experiments stays marked as experimental, as it does in the game.
- Uploads are limited by `WEB_UI_MAX_UPLOAD_MB`; raise it for large worlds. Old worlds in `/data/world-backups/` are not deleted automatically.

Security:

- Anyone with the password can run any server command and change any file in `/data`. Use a strong `WEB_UI_PASSWORD`.
- The web UI uses plain HTTP. Do not publish port 8080 to the internet; use it on your LAN, through a VPN, or behind a reverse proxy with HTTPS.
- Sessions use a `SameSite=Strict` cookie, and requests from other sites are refused. Failed sign-ins are logged and slowed down.

## IPv6 same-port fix

> **NOTE**: This fix is only needed with the legacy `TRANSPORT=raknet`. With NetherNet the shim is inert:
> it acts on UDP sockets only and leaves the NetherNet TCP socket untouched, so it can stay enabled.

BDS binds IPv4 and IPv6 on separate ports by default (19132 and 19133).
Bedrock clients do not implement Happy Eyeballs, so a player whose device
resolves the hostname to IPv6 connects to port 19132 over IPv6 and times out
-- the server only accepts IPv6 on 19133. Set `ENABLE_BDS_V6BIND_FIX=true`
to enable a runtime shim ([bds-ipv6fix](https://github.com/poeggi/bds-ipv6fix))
that patches BDS to allow both address families on the same port number, then
set both properties to the same value:

```yaml
environment:
  EULA: "TRUE"
  ENABLE_BDS_V6BIND_FIX: "true"
  SERVER_PORT: 19132
  SERVER_PORT_V6: 19132
ports:
  - "19132:19132/udp"
```

> **NOTE**: `SERVER_PORT_V6` equal to `SERVER_PORT` requires `ENABLE_BDS_V6BIND_FIX=true`;
> without it BDS will crash. Always set the IPv6 port via `SERVER_PORT_V6`,
> do not set ports via `server.properties`.

## Volumes

- `/data` : the location where the downloaded server is expanded and ran. Also contains the
  configuration properties file `server.properties`

> **NOTE**: On hosts with SELinux enabled (for example Fedora or RHEL), add a label option to bind mounts, for example `-v ./data:/data:z`.
> Without the option, SELinux can prevent the container from reading or writing the folder.
> Use `:z` (lower case) if more than one container uses the same folder.
> `:Z` (upper case) gives the folder a private label for one container only. Named volumes do not need the option.

You can create a `named volume` and use it as:

```shell
docker volume create mc-volume
docker run -d -it --name mc-server -e EULA=TRUE \
  -e SERVER_PUBLIC_IP="192.168.1.10" -e SERVER_UDP_PORTS="19140-19155" \
  -p 19132:19132/tcp -p 19140-19155:19140-19155/udp \
  -v mc-volume:/data itzg/minecraft-bedrock-server
```

If you're using a named volume and want the bedrock process to run as a non-root user then you will need to pre-create the volume and `chown` it to the desired user.

For example, if you want the bedrock server to run with user ID 1000 and group ID 1000, then create and chown the volume named "bedrock" using:

```shell script
docker run --rm -v bedrock:/data alpine chown 1000:1000 /data
```

If using `docker run` then simply reference that volume "bedrock" in the `-v` argument. If using a compose file, declare the volume as an external using this type of declaration:

```yaml
volumes:
  bedrock:
    external:
      name: bedrock
```

## Connecting

When running the container on your LAN, you can find and connect to the dedicated server
in the "LAN Games" part of the "Friends" tab, such as:

![](docs/example-client.jpg)

With NetherNet, LAN discovery uses UDP port 7551 broadcasts. If the server does not show in "LAN Games",
add it in the "Servers" tab. Use the IP address of the host and the TCP port (default 19132).

## Permissions

The Bedrock Dedicated Server requires permissions be defined with XUIDs or Xbox GamerTag. Each of `OPS`, `MEMBERS`, and `VISITORS` accepts a comma-separated or newline-separated list of identifiers. For each entry you can use:

- **XUID** — a 16+ digit number (e.g. `2535453759792258`). You can look these up with tools like [MCProfile](https://mcprofile.io/); the XUID is also printed in the server log when a player joins.
- **Xbox gamertag** — if the value is not a long numeric XUID, it is treated as a gamertag and resolved to an XUID at startup via the [MCProfile API](https://mcprofile.io/api/v1/bedrock/gamertag). This allows using names instead of numbers.

There are 3 levels of permissions and 3 options to configure each group:

You can mix XUIDs and gamertags in the same list. The API base URL used for resolving gamertags can be overridden with `RESOLVE_XUID_API_URL` (default: `https://mcprofile.io/api/v1/bedrock/gamertag`).

- `OPS` is used to define operators on the server.
```shell
-e OPS="1234567890,0987654321,player1"
```
- `MEMBERS` is used to define the members on the server.
```shell
-e MEMBERS="1234567890,player2"
```
- `VISITORS` is used to define visitors on the server.
```shell
-e VISITORS="player3,player4"
```

`docker-compose.yml` example:
```yml
    environment:
      OPS: |
        1234567890
        player1
      MEMBERS: |
        player2
      VISITORS: |
        player3
        player4
```

## Allowlist

There are two ways to handle a whitelist:

The first is to set the `ALLOW_LIST` environment variable to true and map in an [allowlist.json](https://minecraft.wiki/w/Whitelist.json) file (previously known as "whitelist.json") that is custom-crafted to the container.

The other is to set the `ALLOW_LIST_USERS` environment variable to a comma-separated or newline-separated of gamer tag usernames and their corresponding XUIDs. Each username should be followed by its XUID, separated by a colon. The server will use these details to match the player.

There are various tools to look XUIDs up online and they are also printed to the log when a player joins the server.

```shell
-e ALLOW_LIST_USERS="player1:1234567890,player2:0987654321"
```

`docker-compose.yml` example:
```yml
    environment:
      ALLOW_LIST_USERS: |
        player1:1234567890
        player2:0987654321
```

## Variables

Custom server variables are supported by Bedrock. Details and usage instructions can be found on the official bedrock documentation, located here:

- [Variables & Secrets - Minecraft Creator Docs](https://learn.microsoft.com/en-us/minecraft/creator/documents/scriptingservers?view=minecraft-bedrock-stable#variables-and-secrets)
- [Variables & Secrets - minecraft/server-admin example](https://learn.microsoft.com/en-us/minecraft/creator/scriptapi/minecraft/server-admin/serversecrets?view=minecraft-bedrock-experimental#getplayerprofilets-1)

Custom server variables are passed in as comma-separated or newline-separated simple key-value pairs or as a full JSON string.

Server variables are parsed into their most likely type (number-like turn into numbers, all other inputs are treated as string) using [jq's `fromjson` command](https://jqlang.github.io/jq/manual/#convert-to-from-json). In the example below, `var1` is a string, `var2` is a number, and `var3` is a string. 

For greater control on types, users can provide a full string JSON representation that is used as-is.

All variables are written to the variables file located at `config/default/variables.json`. There is no support for Module-specific variable handling at this time.

```shell
# passing in simple expressions
-e VARIABLES="var1=customStringValue,var2=1234,var3=true"

# pass in a full json object:
-e VARIABLES='{"mobSpawnRate":22,"enableCheats":true,"worldArray":["My World", "Abc", 123]}'
```

`docker-compose.yml` example:
```yml
    environment:
      VARIABLES: |
        var1=customStringValue
        var2=1234
        var3=true
```

## Mods Addons

Also known as behavior or resource packs, in order to add mods into your server you can follow these steps, tested with [OPS (One Player Sleep)](https://foxynotail.com/addons/ops/) and [bedrocktweaks](https://bedrocktweaks.net/resource-packs/)

> **Tip:** You can import an archive at startup by setting `MC_PACK` to the in-container path (see [Environment Variables](#environment-variables)). The archive is unpacked: `behavior_packs/` and `resource_packs/` go to the server's pack folders; if the archive contains a world (`level.dat`), the rest goes to `worlds/{LEVEL_NAME}`.

1. Install the mcpack or mcaddon on the client side first, just to make it easier to copy the files to the server, for Windows 10 files should be located on `C:\Users\USER\AppData\Local\Packages\Microsoft.MinecraftUWP_*\LocalState\games\com.mojang`.
2. Copy over the folders of the mods from either behavior_packs or resource_packs into the server's volume.
> If you want to install them without using a client you should be able to unzip the mods directly into the server's volume, .mcaddon should go into behavior_packs and .mcpack into resource_packs. Both .mcaddon and .mcpack are actually renamed .zip files.
3. Lastly create on the server's volume `worlds/$level-name/world_behavior_packs.json`, you'll need to add an entry for each mod like on the previous manifest.json, we only need the uuid now called pack_id and the version replacing dots with commas and double quotes with [ ].
> You can also create a `worlds/$level-name/world_resource_packs.json` but I have seen that putting both resource and behavior packs inside the same json works just fine
```
[
	{
		"pack_id" : "5f51f7b7-85dc-44da-a3ef-a48d8414e4d5",
		"version" : [ 3, 0, 0 ]
	}
]
```
4. Restart the server and the mods should be enabled now! when connecting you will get a prompt asking if you want to "Download & Join" or just "Join", You need to Download & Join if you want to actually see the new resource pack added to the server.
This prompt is exclusive to resource packs as these alter how minecraft looks while behavior packs alter how minecraft functions and don't need to be downloaded or installed on the client side.
> If you want to force the resource pack on all clients, there's an option `texturepack-required=false` in `server.properties` that should be changed to `true`.
> Resource packs can be deleted by going into Settings > Storage > Cached Data, then selecting the pack and clicking on the trash can.

For more information [FoxyNoTail](https://www.youtube.com/watch?v=nWBM4UFm0rQ&t=1380s) did a video explaining the same on a server running on Windows.

## More information

For more information about managing Bedrock Dedicated Servers in general, [check out this Reddit post](https://old.reddit.com/user/ProfessorValko/comments/9f438p/bedrock_dedicated_server_tutorial/).

## Executing server commands

This image comes bundled with a script called `send-command` that will send a Bedrock command and argument to the Bedrock server console. The output of the command only be visible in the container logs.

For example:

```
docker exec CONTAINER_NAME_OR_ID send-command gamerule dofiretick false
```

Alternatively, with stdin and tty enabled (such as using `-it`), attach to the container's console by its name or ID using:

```shell script
docker attach CONTAINER_NAME_OR_ID
```

While attached, you can execute any server-side commands, such as op'ing your player to be admin:

```
gamerule dofiretick false
```

When finished, detach from the server console using Ctrl-p, Ctrl-q

## Deploying with Docker Compose

The [examples](examples) directory contains [an example Docker compose file](examples/docker-compose.yml) that declares:
- A service running the bedrock server container. In the example is named "bds", short for "Bedrock Dedicated Server", but you can name the service whatever you want.
- The service exposes TCP port 19132 and UDP ports 19140-19155 for NetherNet. For more information, see [NetherNet](#nethernet).
  - For LAN only: Replace `192.168.1.10` with the IP address of the Docker host.
  - For Internet: Replace `192.168.1.10` with a static public IP address, or `<public_ip>` to look up your current IP at startup.
- EULA must be true, other env variables can be defined to configure the server here as well.
- A volume attached to the service at the container path `/data`

```yaml
services:
  bds:
    image: itzg/minecraft-bedrock-server
    environment:
      EULA: "TRUE"
      # NetherNet: replace 192.168.1.10 with the IP address of the Docker host
      # If this server is meant to be accessible over the internet and has a dynamic IP, you
      # can use "<public_ip>" in place of an IP address to resolve your public IP on startup
      SERVER_PUBLIC_IP: "192.168.1.10"
      SERVER_UDP_PORTS: "19140-19155"
    ports:
      # Note the newer NetherNet protocol uses different ports to RakNet
      - "19132:19132/tcp"
      - "19140-19155:19140-19155/udp"
    volumes:
      - ./data:/data
    stdin_open: true
    tty: true
```

Start the server and run in the background using:

```bash
docker compose up -d
```

You can follow the logs at any time using:

```bash
docker compose logs -f
```

## Deploying with Easypanel

[Easypanel](https://easypanel.io) is a self-hosted Docker deployment platform, and this image has a one-click deployment template there (Minecraft Bedrock Server):

[![Deploy on Easypanel][easypanel-btn]][easypanel-deploy]

[easypanel-btn]: https://easypanel.io/img/deploy-on-easypanel-40.svg
[easypanel-deploy]: https://easypanel.io/templates/minecraft-server-bedrock

## Deploying with Kubernetes

The [examples](examples) directory contains [an example Kubernetes manifest file](examples/kubernetes.yml) that declares:
- a peristent volume claim (using default storage class)
- a pod deployment that uses the declared PVC
- a service of type LoadBalancer

The pod deployment includes some examples of configuring the server properties via environment variables:
```yaml
env:
- name: EULA
  value: "TRUE"
- name: GAMEMODE
  value: survival
- name: DIFFICULTY
  value: normal
```

The file is deploy-able as-is on most clusters, but has been confirmed on [Docker for Desktop](https://docs.docker.com/docker-for-windows/kubernetes/) and [Google Kubernetes Engine](https://cloud.google.com/kubernetes-engine/docs/):

```bash
kubectl apply -f examples/kubernetes.yml
```

You can follow the logs of the deployment using:

```bash
kubectl logs -f deployment/bds
```

## Community Solutions

- [kaiede/minecraft-bedrock-backup image](https://hub.docker.com/r/kaiede/minecraft-bedrock-backup) by @Kaiede
- [ghcr.io/edward3h/mc-webhook](https://github.com/edward3h/minecraft-webhook) by @edward3h
- [Minecraft Bedrock Server Bridge](https://github.com/macchie/minecraft-bedrock-server-bridge) by @macchie
- [Admincraft](https://github.com/joanroig/Admincraft) by @joanroig
- [Bedrock Server Manager Using itzg docker image](https://github.com/mugh/minecraft-bedrock-server-manager) by @mugh

## Tutorials
[@TheTinkerDad]([url](https://github.com/TheTinkerDad)) provides an excellent tutorial on how to host multiple instances on a single port (19132) so that it's discoverable: https://www.youtube.com/watch?v=ds0_ESzjbfs

## Contributing

> When trying to build this Docker Image, ensure that all `.sh` files have a end of line sequence of `LF` not `CLRF` or the build will fail.
