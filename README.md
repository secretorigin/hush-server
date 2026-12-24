# Hush Server

Store meeting recordings on your computer, transcribe them locally with Whisper, and search your notes from Hush. No paid API, GPU, or Hush account required.

## 1. Start the server

Install [Git](https://git-scm.com/downloads) and [Docker with Compose v2](https://docs.docker.com/get-started/get-docker/) on macOS or Linux. Start Docker, then paste this command into your terminal.

```sh
git clone https://github.com/secretorigin/hush-server.git && cd hush-server && ./setup.sh
```

**Wait for “API ready” and “Whisper passed its health check.”** The first run downloads the model and generates your own access keys. This can take a few minutes.

Already downloaded the project? Run `./setup.sh` inside the project folder. It keeps your existing keys.

## 2. Connect your iPhone

The server starts at `http://127.0.0.1:17860` on your computer. Your phone needs a trusted HTTPS address.

If you already have an HTTPS reverse proxy, point it at the local address above. Otherwise, one option is to install [Tailscale](https://tailscale.com/download) on both devices, join the same private network, and run this on your computer.

```sh
tailscale serve --bg http://127.0.0.1:17860
```

In Hush on your iPhone, enable server mode and fill in two fields.

| Field | What to enter |
| --- | --- |
| Server URL | The HTTPS address without `/v1` |
| Token | The value after `HUSH_TOKEN=` in the hidden file `hush-server/.env` |

**Keep the token private.** It grants full access to your recordings. Never share your `.env`, screenshots of keys, or the output of `docker compose config`.

For Apple Watch, send the settings to your watch from Hush on your iPhone. Record a short sentence, stop recording, and open the recording to check its transcript.

## Reference

<details>
<summary>Requirements and troubleshooting</summary>

Use Linux or macOS with Docker Compose v2, a running Docker engine, sh, curl, and OpenSSL. The containers target Linux on amd64 and arm64. For the base model, start with 2 CPU cores, 4 GB of memory for Docker, and 8 GB of free disk space plus room for recordings. These are estimates. The first run needs internet access for images, dependencies, and model weights.

The installer creates three random keys in a file with mode 600. It builds the API, starts both containers, checks that anonymous requests return 401, and checks Whisper at /health.

```sh
docker compose --profile local ps
docker compose --profile local logs --tail 30
docker compose --profile local stop
docker compose --profile local start
```

If startup fails, check the port, registry access, and model download. If transcription fails while the model is loading, retry processing in the app.

</details>

<details>
<summary>Privacy, backups, and upgrades</summary>

Each server is for one owner. The API and transcription worker can read the audio. The default worker runs locally. External workers receive audio or text, so only configure endpoints you trust. Restrict network access and keep port 9000 private.

The server does not encrypt Docker volumes. Use disk encryption and protect Docker access. Stop the services and back up the recordings volume and, if enabled, the hush_database volume together. Store .env separately in a secure location. Restore both volumes under the original project name with the services stopped, restore .env, and run ./setup.sh. Never run docker compose down -v on a live archive.

To rotate keys, finish pending uploads first unless you need to revoke access immediately. Run openssl rand -hex 32 separately for each key, update .env, restart with ./setup.sh, and reconnect devices.

**Upgrading from an earlier build?** The owner key is now HUSH_TOKEN. Move the existing value to that variable before starting. Stop the previous stack first. The service name, database names, tables, and HTTP headers have changed. Use matching clients and workers. Existing PostgreSQL installations need a manual migration before upgrading. Test on a backup first.

For routine updates, back up the archive, run git pull --ff-only, then run ./setup.sh.

</details>

<details>
<summary>Configuration and optional services</summary>

Edit .env in the project folder.

| Setting | Purpose |
| --- | --- |
| PORT | Host port, default 17860 |
| HUSH_TOKEN | Full owner access |
| READ_TOKEN | Read recordings, search, ask questions, and use MCP |
| WRITE_TOKEN | Upload only, for Apple Watch |
| ASR_MODEL | base by default, tiny for lower resource use, small for a larger model |
| ASR_URL | Defaults to http://whisper:9000/asr?output=json |
| ASR_URL_RU, ASR_URL_EN, ASR_URL_DE | Optional language-specific endpoints |
| SUMMARY_URL | Optional endpoint that receives text and language |
| RAG_URL | Optional base URL for /embed and /answer |
| WORKER_TOKEN | Shared secret sent in X-Hush-Worker |
| MCP_ORIGIN | Allowed HTTPS origin for MCP |
| HUSH_DB_PASSWORD | Random hex password for optional PostgreSQL |

Summaries and questions require separate compatible workers. To use external transcription, set ASR_URL and start the API with `docker compose up -d --build hush`. The worker accepts a multipart audio_file and returns JSON with a text field. The language query parameter is omitted for automatic detection.

For a new PostgreSQL archive, add `COMPOSE_FILE=compose.yaml:compose.postgres.yaml` to .env and set HUSH_DB_PASSWORD to the output of `openssl rand -hex 32`. Audio stays in the recordings volume.

</details>

<details>
<summary>HTTP API and tests</summary>

Send `Authorization: Bearer <token>`. Use lowercase UUIDs for recording IDs.

| Request | Behavior |
| --- | --- |
| GET /v1/notes | List recordings with an optional q filter |
| PUT /v1/notes/{id} | Upload M4A up to 512 MiB with X-Created in Unix seconds and X-SHA256 in lowercase hex |
| GET /v1/notes/{id} | Download audio or add ?details=1 for JSON |
| POST /v1/notes/{id}/reprocess | Retry processing or add ?only=summary for a new summary |
| DELETE /v1/notes/{id} | Delete a recording as the owner |
| POST /v1/search | Send `{"query":"project"}` to get matching IDs |
| POST /v1/ask | Send `{"question":"What did we decide?"}` with RAG enabled |
| GET /v1/watch-config | Get the watch upload token as the owner |
| POST /mcp | Use MCP with READ_TOKEN |

Set X-Language to auto for detection or en for English. Set X-Summary-Language to en for English summaries. Both headers default to ru when omitted. Uploads return 201 for a new file, 204 for an identical retry, or 409 for a conflict. Check X-Hush-SHA256 for the stored digest. The server processes recordings sequentially.

Run the tests with Go 1.23 or later.

```sh
cd server
unset HUSH_TEST_EMPTY_DATABASE
go test -race ./...
go vet ./...
```

</details>

---

Built by [@secretorigin](https://github.com/secretorigin) · [Website](https://kandakov.me) · [Report an issue](https://github.com/secretorigin/hush-server/issues)
