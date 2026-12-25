# CLAUDE.md — AI Assistant Guide for mediamtx-path-viewer

## Project Overview

**mediamtx-path-viewer** is a lightweight Go web dashboard that monitors active stream paths from a [MediaMTX](https://github.com/bluenviron/mediamtx) server via its REST API. It displays real-time stream information with video playback (HLS/WebRTC), viewer counts, and protocol-specific stream links.

## Tech Stack

- **Backend:** Go 1.26 (standard library `net/http` router)
- **Frontend:** Go `html/template`, Bootstrap 5.3.9 (dark theme), HTMX 2.0.11, HLS.js 1.7.5
- **Build:** Docker (Alpine), GoReleaser, npm scripts (dev tooling only)
- **Dependencies:** Minimal — `godotenv` for env loading, `env_logger`/`logrus` for logging

## Project Structure

```
├── main.go                 # Entry point, HTTP routing, env loading
├── main_types.go           # Data structures (HTMLdata, MediaMTX, Path, Session)
├── mediamtx.go             # MediaMTX REST API client and data formatting
├── static.go               # Serves css/js/pictures, pre-compressed and with ETags
├── viewer_test.go          # Tests, run against a fake MediaMTX API
├── version/
│   └── version.go          # Version/build info management
├── static/
│   ├── css/                # Bootstrap CSS (minified)
│   ├── js/                 # app.js (our own code), HTMX, HLS.js, Bootstrap (minified)
│   ├── html_templates/     # Go HTML templates (index, path_list)
│   └── pictures/           # Favicon
├── dockerfile              # Docker image definition (golang:1.26-alpine)
├── .goreleaser.yml         # Cross-platform release builds
├── .github/workflows/      # CI: release_build.yml (tag-triggered)
├── injectGitVars.sh        # Generates gitinfo.go with git metadata
├── package.json            # npm dev scripts (wgo, air, docker builds)
└── go.mod                  # Go module definition
```

## Key Architecture Decisions

- **Embedded static assets** — All CSS, JS, HTML templates, and images are embedded into the binary via `//go:embed static`, producing a single self-contained executable.
- **HTMX for dynamic content** — Stream list and viewer counts update via HTMX partial page replacement, avoiding a JavaScript framework.
- **Code generation** — `go generate` runs `injectGitVars.sh` to produce `gitinfo.go` (git-ignored) with build metadata. This must run before building.
- **Tests** — `go generate && go test ./...`; `startViewer` in `viewer_test.go` runs the app against a fake API. The release workflow runs them too.
- **The stream list is merged, not swapped** — `app.js` merges each response of `/connect-to-server/` into the page (`data-group`, `data-path`, `data-part`), so playing videos are not restarted.
- **Players only run when visible** — categories start collapsed, except those this browser remembers as open (`localStorage`); collapsing one, or scrolling a card away, destroys its player.
- **Streams that are not ready** (`data-player=""`) show a play button. It requests the HLS URL, which makes MediaMTX start an on-demand source.

## Development Workflow

### Prerequisites

- Go 1.26+
- Node.js/npm (for dev scripts only)
- A running MediaMTX server (for functional testing)

### Running Locally

1. Create a `.env` file with required environment variables (see below)
2. Run code generation + start the app:
   ```sh
   npm run test          # go generate && go run .
   ```
3. Or use watch mode for live reload:
   ```sh
   npm run wgo           # go generate && wgo (requires wgo installed)
   npm run air           # go generate && air (requires air installed)
   ```

### Building

```sh
go generate && go build .                   # Local binary
npm run build_docker                        # Docker image (stable tag)
npm run build_docker_beta                   # Docker image (beta tag)
```

### Important: Always run `go generate` before building

The build requires `gitinfo.go` to be generated. All npm scripts handle this automatically. If building manually, run `go generate` first (or `sh injectGitVars.sh`).

### Releasing

Releases are automated via GitHub Actions. Push a git tag to trigger GoReleaser, which builds binaries for Linux (amd64) and Windows (amd64).

## Environment Variables

**Required:**
| Variable | Description |
|---|---|
| `MEDIAMTX_API_URL` | MediaMTX API server address (`http://` when no scheme is given; a port in it wins over `MEDIAMTX_API_PORT`) |
| `MEDIAMTX_WEBRTC_URL` | WebRTC stream base URL |
| `MEDIAMTX_HLS_URL` | HLS stream base URL |

**Optional:**
| Variable | Default | Description |
|---|---|---|
| `MEDIAMTX_API_PORT` | `9997` | MediaMTX API port |
| `MEDIAMTX_USERNAME` | _(empty)_ | Basic auth username |
| `MEDIAMTX_PASSWORD` | _(empty)_ | Basic auth password |
| `MEDIAMTX_RTMP_URL` | _(empty)_ | RTMP stream base URL |
| `MEDIAMTX_RTSP_URL` | _(empty)_ | RTSP stream base URL |
| `MEDIAMTX_MOQ_URL` | _(empty)_ | MoQ (Media-over-QUIC) stream base URL — MediaMTX serves a browser player at this address (default port 8892) |
| `MEDIAMTX_SRT_URL` | _(empty)_ | SRT base URL, e.g. `srt://host:8890` — the path is appended as `?streamid=read:{path}`, not as a URL path |
| `MEDIAMTX_PLAYBACK_URL` | _(empty)_ | MediaMTX playback server base URL (enables recording segment playback) |
| `MEDIAMTX_SHOW_SOURCES` | `false` | Show the source URL of pulled paths in the stream detail. The app has no login, so everyone sees them |
| `MEDIAMTX_CENSOR_SOURCES` | `true` | Replace logins and query values in those URLs, see `shareableSource` |
| `APP_PORT` | `8080` | Web server listen port |
| `APP_PATH` | _(empty)_ | URL base path prefix (e.g., `/monitor`) |

## MediaMTX Control API Reference

**Docs:** https://mediamtx.org/docs/references/control-api
**OpenAPI spec:** https://github.com/bluenviron/mediamtx/blob/main/api/openapi.yaml
**Current version at time of writing:** v1.23.0

> **Notes:**
> - Deprecated fields are only a fallback for older servers, in the `Legacy*` struct fields.
> - Endpoints were renamed in v1.21 (`/v3/hlsmuxers/list` → `/v3/hls/muxers/list`). `getList` tries the new name first and the old one on a 404. A disabled protocol also gives a 404.
> - `online` is true for a configured source that delivers nothing, for example on-demand RTSP. `available` tells if there is something to watch. See the `status*` constants.
> - `/v3/recordings/list` and `/v3/recordings/get/{name}` open every segment to get the duration and can take minutes. From v1.23 the overview uses `/v3/paths/list?includeRecordings=true` instead (`findRecordings`).

All endpoints are paginated via `?page=N&itemsPerPage=N` where applicable.

### Currently Used Endpoints
- `GET /v3/paths/list` — All active paths (paginated)
- `GET /v3/paths/get/{name}` — Single path details (source, available/online, tracks2, readers, inboundFramesInError)
- `GET /v3/config/paths/get/{name}` — Source URL of a pulled path (only with `MEDIAMTX_SHOW_SOURCES`)
- `GET /v3/info` — Server version + startup time (uptime)
- `GET /v3/hls/muxers/list` — HLS muxers (per-path bytesSent)
- `GET /v3/hls/sessions/list` — HLS reader sessions (remoteAddr, user, isCDN, outboundBytes) — per-viewer HLS + geo
- `GET /v3/rtsp/sessions/list` + `GET /v3/rtsps/sessions/list` — RTSP + RTSPS (TLS) sessions
- `GET /v3/rtmp/conns/list` + `GET /v3/rtmps/conns/list` — RTMP + RTMPS (TLS) connections
- `GET /v3/srt/conns/list` — SRT connections (RTT, send/receive rate, link capacity, loss)
- `GET /v3/webrtc/sessions/list` — WebRTC sessions (candidates, RTP metrics)
- `GET /v3/moq/sessions/list` — Media-over-QUIC sessions (new in v1.19.0)
- `GET /v3/recordings/get/{name}` — Segments of one recording
- `GET /v3/recordings/list` — Only for servers before v1.23

> **Note:** Kick endpoints (`POST .../kick/{id}`) are deliberately NOT exposed — the dashboard has no login, so proxying kick actions would let anyone with page access disconnect sessions. Revisit once the app has its own authentication.

### Available but Unused Endpoints

| Group | Endpoints | Key Data Available |
|-------|-----------|-------------------|
| **Global Config** | `GET /v3/config/global/get`, `PATCH .../patch` | Full server configuration |
| **Path Config** | `GET/POST/PATCH/DELETE /v3/config/paths/...` | Path configuration CRUD |
| **Path Defaults** | `GET /v3/config/pathdefaults/get`, `PATCH .../patch` | Default path config |
| **RTSP Connections** | `GET /v3/rtspconns/list`, `GET .../get/{id}` | remoteAddr, session, tunnel, bytes (raw conns; sessions are used instead) |
| **Single-item gets** | `GET /v3/{type}/get/{id}` for all session/conn types | Same data as list, one item |
| **Kick** | `POST .../kick/{id}` for all session/conn types | Disconnect a session (see note above) |
| **Recording detail** | `DELETE .../deletesegment` | Segment deletion |

## Source Code Guide

### main.go
- `main()` — Parses flags, loads env, creates the HTTP clients, starts the server
- `setupRoutes()` — `handlePage` registers full pages, `handlePartial` the content loaded by HTMX (404/502 on API errors):
  - `/`, `/recordings/`, `/monitoring/` — Pages
  - `/connect-to-server/`, `/recordings-list/`, `/monitoring-list/` — Their content
  - `/stream-detail/{name...}`, `/recording-detail/{name...}` — Modal content
  - `/viewCount/{name...}` — Viewer count in the stream modal
- `getMonitoringData()` — Collects everything for the monitoring page
- `getEnv()` — Loads `.env` file and reads all environment variables with defaults/validation

### main_types.go
- `Path`, `PathTrack`, `Recording`, `*Session`, `*Conn` — API objects plus derived fields for the templates
- `HTMLdata`, `RecordingsHTMLdata`, `MonitoringHTMLdata`, ... — Template data

### mediamtx.go
- `buildAPIBase()`, `mediamtxAPIRequest()`, `getList()` — API access, paging, fallback to old endpoint names
- `getMediamtxPaths()` / `getMediamtxPath()` / `formatPathData()` — Paths with status, tracks, URLs and names
- `getMediamtxRecordings()` / `findRecordings()` / `getPlaybackSegments()` — Recordings
- `getMediamtxMonitoring()` / `Monitoring.format()` — All session/connection lists, fetched in parallel
- `lookupGeoIP()` / `applyGeoData()` — GeoIP via ip-api.com, public IPs only, cached
- `buildStreamSummaries()` — Per-path viewer/bandwidth aggregation

### static/js/app.js
Players, list merging, search/filter, refreshing, error banner, modals, copy buttons (`data-copy`) and recording playback (`data-play`).

## Code Conventions

- **Naming:** CamelCase for Go identifiers; `UPPER_SNAKE_CASE` for environment variable references
- **Error handling:** `log.Should(err)` for non-critical errors (log and continue); `log.Fatalf()` for fatal startup errors; standard `(value, error)` return tuples for API functions
- **Logging:** Uses `env_logger` (wraps logrus) — log level controlled via `LOG` env var
- **Templates:** Go `html/template` with `{{.Field}}` syntax; templates parsed once at startup
- **Frontend interactivity:** HTMX attributes (`hx-get`, `hx-trigger`, `hx-swap`) to load content, `app.js` for the rest; no JavaScript framework
- **Path names:** Used unchanged in URLs and `data-path`; never turn them into IDs, `a/b-c` and `a-b/c` would collide

## Files to Never Commit

- `.env` — Contains server credentials and URLs
- `gitinfo.go` — Auto-generated by `go generate`; listed in `.gitignore`
- `node_modules/` — Dev dependencies
- `config.json` — Local configuration

## Common Tasks for AI Assistants

- **Adding a new route:** Add handler in `setupRoutes()` in `main.go`, create HTML template in `static/html_templates/`
- **Adding a new environment variable:** Add to `getEnv()` in `main.go`, document in `dockerfile` ENV block, and add to the table above
- **Modifying stream display:** Edit `static/html_templates/path_list.html` (Go template + HTMX)
- **Adding a new static file:** Place in `static/` directory (it's auto-embedded); css, js and pictures are served automatically by `static.go`
- **Changing API integration:** Modify functions in `mediamtx.go`; add new fields to `Path` struct in `main_types.go`
