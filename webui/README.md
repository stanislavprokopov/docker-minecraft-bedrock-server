# bds-web

The web dashboard of the image, started by `bedrock-entry.sh` when `ENABLE_WEB_UI=true`.
User documentation is in the "Web UI" section of the repository README.

It is a single Go binary using only the standard library, with `html/template` pages and
[htmx](https://htmx.org) for partial updates. The console is streamed with server-sent events.

| File | Purpose |
|---|---|
| `main.go` | configuration, routes, security headers |
| `auth.go` | password sign-in, sessions, cross-site request checks |
| `server.go` | finds the `bedrock_server` process, sends commands to its stdin, status and resource usage |
| `console.go` | follows `/data/logs/console.log`, keeps recent lines, tracks players, captures command responses |
| `gamerules.go` | parses the output of `gamerule` |
| `files.go` | file manager confined to `/data` with `os.Root` |
| `addons.go` | installs `.mcaddon` / `.mcpack` archives and edits the world pack files |
| `nbt/` | reads and writes Bedrock's little-endian NBT and the `level.dat` header |
| `leveldat.go` | queue of `level.dat` changes, applying them before the server starts, the viewer tree |
| `experiments.go` | experiments, and the list of experiment names read from the installed server binary |
| `updates.go` | looks up the newest server version for the update notice |
| `worlds.go` | world upload: unpacks `.mcworld` / `.zip`, queues a replacement, swaps it in before the server starts |
| `worlddownload.go` | world download as `.mcworld`; a running world is snapshotted between `save hold` and `save resume` |
| `world.go` | experiments and `level.dat` pages, server restart |
| `handlers.go`, `templates.go`, `templates/` | pages and partials |

## level.dat changes and restarts

The server keeps `level.dat` in memory and writes it back when it saves, so the web UI never writes it while the
server runs. Changes are queued in `/data/.level-dat-edits.json`, and `bedrock-entry.sh` runs
`bds-web prepare-start` before each server start. It also swaps in an uploaded world that replaces the current one
(queued in `/data/.world-import.json`, unpacked in `/data/.world-import/`), before the level.dat changes.

**Restart server** creates `/data/.restart-requested` and sends `stop`. When the server has stopped,
`bedrock-entry.sh` sees the file, applies the queued changes and starts the server again in the same container.

**Update now** writes `update` into the same file. `bedrock-entry.sh` then stops its helpers, including the web UI,
and runs itself again with the environment it was started with (read from `/proc/$$/environ`, because the script
changes exported variables such as `VERSION`). That repeats the version lookup and download of a container start,
while entrypoint-demoter stays PID 1, so `docker stop` keeps working.

## Bundled assets

`static/` holds copies so the UI works without internet access. Update them by downloading new versions:

| File | Version | Source |
|---|---|---|
| `htmx.min.js` | 2.0.11 | https://unpkg.com/htmx.org@2.0.11/dist/htmx.min.js |
| `sse.min.js` | htmx-ext-sse 2.2.4 | https://unpkg.com/htmx-ext-sse@2.2.4/dist/sse.min.js |
| `pico.min.css` | Pico CSS 2.1.1 | https://unpkg.com/@picocss/pico@2.1.1/css/pico.min.css |

## Development

```bash
go test -race ./...

# run against a copy of a server's data directory
WEB_UI_PASSWORD=dev go run . -data /path/to/data -addr :8080
```

Outside the container there is no `bedrock_server` process, so the dashboard shows the server as stopped and
commands fail, but files and add-ons work.
