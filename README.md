# Ink Alibi

A real-time social-deduction drawing party game. Everyone draws the same secret word, live, on their own canvas, except 1–3 impostors who only get a hint. Vote them out before they take over. Modes: Classic, One Canvas, Twins, Infection. 3–30 players per room, phones and desktops, English + Georgian, admin console for events.

- **Try it locally:** `make run`, then open http://localhost:8080

## Stack

- `server/`: Go 1.27, one static binary (~9 MB) with the web client embedded; only dependency `gorilla/websocket`. Everything lives in memory; `/data` holds only admin secrets, bans, settings, match history and custom sound packs.
- `web/`: Vite + strict TypeScript, no framework, HTML5 canvas. About 31 KB gzipped JS for the game.

| Command | Does |
|---|---|
| `make run` | Build and run locally on :8080 |
| `make dev` | Dev mode with hot reload (Vite on :5173, server on :8080) |
| `make test` | `go vet` + all Go tests with the race detector + TypeScript check |
| `make build` | Production binary `server/bin/inkalibi` |
| `scripts/deploy.sh` | Test, build, image, load it onto the panel host |

## Deploying on RivetPanel

The game runs as a **container app** with a **web address**, the same setup as Bluntly. The image is loaded straight into the VPS's Docker; nothing goes to a registry.

**First time**
1. `scripts/deploy.sh` prints a tag such as `inkalibi:1.0.0-20261128-1500`.
2. Create the container app (`POST /api/v1/containers`):
   - image `docker.io/library/<tag>`
   - 256 MiB memory, 1 CPU
   - volume `data` mounted at `/data`
   - user `65532:65532`
   - `start: true`
3. Add the web address (`POST /api/v1/bots/<id>/web-addresses`) with slug `inkalibi`, port `8080`, health path `/healthz`, plus the `xenyc.ge` user domain. This gives you `inkalibi.snappages.click` and `inkalibi.xenyc.ge`.
4. Open `https://inkalibi.xenyc.ge/setup`. Paste the setup code from Files → `volumes/data/admin-token.txt` (or copy it from the app's log), then set your admin password and (optionally) the DeepSeek key.

**Updates**
1. Run `scripts/deploy.sh`.
2. Call `PUT /api/v1/bots/<id>/container {"image":"docker.io/library/<new tag>"}`. Always use a new tag, and never use the panel's "pull" button.
3. A restart ends live rooms, so deploy between events.

**Environment** (all optional; the image sets sensible defaults)

| Variable | Default | Meaning |
|---|---|---|
| `CLIENT_IP_HEADER` | `X-Real-IP` (in image) | The only header trusted for the visitor IP. RivetPanel sets it. |
| `ADMIN_TOKEN` | – | If set, this is the admin password and `/setup` is skipped |
| `DEEPSEEK_API_KEY`, `DEEPSEEK_MODEL` | – / `deepseek-chat` | If set, they override the key saved in the admin console |
| `AI_MAX_PER_HOUR` | 60 | AI generations per hour, server-wide |
| `MAX_CONNS_PER_IP` | 40 | Sockets per client IP. A 30-player party on one network fits; raise it for bigger crowds behind one IP |
| `MAX_ROOMS_PER_IP` | 5 | Live rooms one IP can create |
| `MAX_ROOMS`, `MAX_CONNS` | 500, 1500 | Global caps |
| `GOMEMLIMIT`, `GOGC` | 180MiB, 50 (in image) | Go memory tuning for the 256 MiB container |

**Sound pack limits** (fixed in `server/internal/look/packs.go`)

| Limit | Value |
|---|---|
| One sound (single upload or zip entry) | 10 MiB |
| Zip upload body | 100 MB (100,000,000 bytes; Cloudflare's free plan refuses bodies over 100 MB anyway) |
| Unpacked bytes taken from one zip | 150 MiB (zip-bomb guard) |
| One pack | 160 MiB |
| All packs together | 1 GiB (`storage_full` when exceeded) |
| Packs | 20 |

Uploads never sit in memory or in `/tmp` (RAM-backed in the container): a zip is streamed to `sounds/.upload-*.zip` on the data volume, each entry is unpacked one at a time into `sounds/.staging-*/`, and the files are renamed into place only when every entry passed. Leftovers from an interrupted upload are removed on the next start. The 30 s server read timeout is lifted to 20 minutes for signed-in admin uploads only.

Behind RivetPanel, raise the web address's request body cap to about 110 MB so a full 100 MB zip (plus headers) gets through. The panel's default is 100 MiB (`RIVET_SITES_MAX_BODY_BYTES`); set it per site with `PATCH /api/v1/sites/<site id> {"max_body_bytes": 115343360}` (the site created for the web address). The panel's proxy allows 10 minutes to read an upload.

## First-run setup (any host)

Until setup is done, the server writes a one-time setup code to `admin-token.txt` in its data folder (`DATA_DIR`) and prints it once per start in the log:

```
{"level":"WARN","msg":"first-run setup pending: open /setup","file":"/data/admin-token.txt","code":"…","generated":true}
```

Open `/setup` and paste the code. Where the file is:

- **Docker / Docker Compose:** `/data/admin-token.txt` inside the container, or your mounted data volume on the host.
- **RivetPanel:** the app → Files → `volumes/data/admin-token.txt` (the volume exists once the app is created with a volume named `data` mounted at `/data`).
- **Running locally:** `server/data/admin-token.txt`.

The code stops working (and the file is deleted) once setup is finished, and it is never logged again after that. With `ADMIN_TOKEN` set there is no setup code at all.

**Lost admin password:** stop the server, delete `secrets.json` from the data folder (`volumes/data/secrets.json` on RivetPanel, `/data/secrets.json` in Docker, `server/data/secrets.json` locally) and start it again. A new setup code is written and logged. This also removes a DeepSeek key that was saved in the console.
