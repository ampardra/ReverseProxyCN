# ReverseProxyCN · Phase 1

A Go reverse proxy for a seven-container networking lab. It routes HTTP/1.1 by host, method and path, balances requests, limits each client IP, and forwards an independent SSH stream. The proxy uses Go sockets and buffered I/O. It has no third-party dependencies and does not import `net/http`.

[Project report and topology](REPORT.md) · [Routing rules](config/proxy.json) · [Scenario runner](demo.sh)

## Run the lab

Use Linux with a running Docker Engine, Compose v2 and Bash 4.3+. The first build pulls Go, Alpine and Node images and installs the SSH and curl packages. All test traffic originates inside Compose. No host ports, custom DNS settings or local SSH keys are needed.

```bash
git clone https://github.com/ampardra/ReverseProxyCN.git
cd ReverseProxyCN
docker compose up --build -d
docker compose ps
docker compose exec -T client1 curl -i http://shop.test:8080/
docker compose exec -T client1 ssh -p 2222 user@proxy hostname
```

Wait a few seconds on first startup for SSH key generation. Look for `front1`, `shared-backend` and the hostname `ssh-target`. On Linux systems where the Docker socket requires sudo, use `sudo docker compose` for direct commands. For the runner use `sudo -v` followed by `DEMO_SUDO=1 ./demo.sh`. Only Docker commands use sudo in that mode.

## Record or rehearse

Run these alternatives from the repository root. Scene 1 starts the stack itself. Warm the build cache before recording. Use the supplied JSON, run one demo at a time and avoid sending extra requests during the sequence.

```bash
./demo.sh           # press Enter before each scene
./demo.sh --auto    # run all nine assertions without prompts
./demo.sh 7         # rerun one scene with the stack running
```

| Scene | What to watch for |
|---|---|
| 1 | A successful GET on 8080, a config edit and proxy restart, then 8081 works and 8080 refuses. The container ID stays the same. |
| 2 | Changing the host or path changes the HTML. GET /echo uses front2. An unknown path returns 404. |
| 3 | POST /echo uses front1. The 201 response contains the same 12 bytes and both length headers. |
| 4 | The frontend reports the request fields. Its log shows the original response fields. X-Test disappears both ways and X-Keep survives. |
| 5 | Four GETs to /pool alternate front1, front2, front1, front2 on a fresh proxy. |
| 6 | Client 1 receives 200, 200, 200, 429. Client 2 gets 200. Client 1 succeeds again after a real 61-second wait. |
| 7 | The SSH server prints its hostname and waits for input. Client 2 gets HTTP 200. The same SSH session echoes after-http. |
| 8 | Stopping front1 produces 502 on / while /other still returns 200. The runner starts front1 again. |
| 9 | The response ID for /?demo=log selects five matching entries in the saved log. |

Scenes 1 and 6 temporarily edit the mounted JSON and restart the proxy. The runner restores the original file on exit. Scene 8 temporarily stops front1. After an interrupted recording, check `git diff -- config/proxy.json`, confirm the values 8080 and 60 requests, run `docker compose up -d` and restart the proxy. Restarting also resets the in-memory counters and round-robin index before a standalone retake of scene 5.

## Inspect and stop

```bash
docker compose logs --tail 20 proxy
tail -n 10 logs/proxy.log
docker compose down
```

The bind-mounted log stays on disk. Use `docker compose down -v` to also discard the generated lab SSH identity. Only client1 mounts the client key, read-only. The server accepts public-key authentication for the lab user.

## Check the Go code

With Go 1.24 or newer and a C compiler for the race detector, run these from the root.

```bash
go test -race ./...
go vet ./...
docker compose config -q
```

The tests cover fragmented headers, a binary 256 KiB round trip, invalid inputs, repeated fields, a malformed upstream reply, concurrent balancing and the exact fixed-window boundary.

## Scope

The lab handles one HTTP/1.1 request per connection. It supports origin-form targets, request bodies with Content-Length, and responses with a length or delimited by connection close. Each hop uses its own Connection: close. Unsupported transfer codings are rejected. There is no TLS termination, HTTP upgrade, persistent HTTP connection or automatic failover. Use the supplied test network. The HTTP fixture uses Node's built-in HTTP server solely for the frontends and backend.
