# AGENTS.md

## Structure

Two **independent Go modules** (no root module — `go build ./...` from the repo root fails):

- `cmd/bot` — Telegram bot (telebot v4) that converts photos to printer-friendly grayscale
- `cmd/blackandwhite` — HTTP image-processing microservice (port 8080) the bot calls
- `services/blackandwhite-rs` — experimental Rust (axum) rewrite of the blackandwhite service, same API/env contract; kept side by side with the Go original for performance comparison

Always run Go commands from inside the respective `cmd/` directory; Rust commands from `services/blackandwhite-rs`.

## Commands

```sh
# Bot (from cmd/bot; Makefile at repo root also works)
make -C . dev          # or repo root: make dev (build + run, loads .env via `include .env`)
go build -o bot1 main.go
go test ./...          # no tests exist yet

# Image service (from cmd/blackandwhite)
go build -o blackandwhite main.go && ./blackandwhite

# Full stack
docker-compose up      # builds both images, reads .env
```

## Environment

- Copy `.env.sample` to `.env`. The root Makefile does `include .env`, so variables come from there for local runs; docker-compose injects the same file into both containers.
- `IMAGE_PROCESSING_SERVER_URL`: `http://localhost:8080` for local runs, `http://blackandwhite:8080` inside docker-compose (the compose service name).
- Two **separate tokens**: `IMAGE_PROCESSING_API_TOKEN` (sent by the bot) must equal `API_TOKEN` (checked by the blackandwhite service). They are distinct variables.
- `TG_BOT_TOKEN` from @BotFather; `TG_ENABLE_LOGGER` (any non-empty value) enables telebot middleware logging.
- `TG_ADMIN_IDS`: comma-separated Telegram numeric IDs allowed to use `/annc`; empty or unset disables the command entirely.
- `users.json` (bot's user registry) is written to the working directory; on SIGTERM the bot saves users and exits.

## Deployment

- `make deploy` (root) rsyncs the bot binary over SSH and restarts the systemd service; needs `BOT_REMOTE_HOST` and `BOT_REMOTE_DIR` in `.env`. Systemd unit lives in `init/bot1.service`.
- Bot version is injected at build time via `-ldflags "-X main.Version=$(git describe --tags --always)"` — new tags change the reported version.
- Docker images are published as `vladsf/bot1` and `vladsf/blackandwhite` (see `cmd/blackandwhite/Makefile`).
