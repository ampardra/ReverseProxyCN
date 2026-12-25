#!/usr/bin/env bash
# Run all scenes with pauses, use --auto to rehearse, or pass one scene number.
set -euo pipefail
cd "$(dirname "$0")"
mode=${1:-guided}
case "$mode" in
    guided|--auto|[1-9]) ;;
    *) echo "Usage: ./demo.sh [--auto | 1..9]" >&2; exit 2 ;;
esac
# Keep the editor, config and temporary files under the invoking user.
if [[ ${DEMO_SUDO:-0} == 1 ]]; then
    docker() { sudo docker "$@"; }
fi
config=config/proxy.json
shop=http://shop.test:8080
backup=$(mktemp -d)
changed=0
stopped=0

die() { echo "FAIL  $*" >&2; exit 1; }
dc() {
    printf '$ docker compose' >&2
    printf ' %q' "$@" >&2
    printf '\n' >&2
    docker compose "$@"
}
restore_config() {
    cp "$backup/original" "$config"
    dc restart proxy
    changed=0
}
cleanup() {
    if ((stopped)); then docker compose start front1 || true; fi
    if ((changed)); then restore_config || { echo "Restore $backup/original to $config" >&2; return 1; }; fi
    rm -rf "$backup"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
docker info >/dev/null || die "Docker Engine must be running and accessible to this user."
cp "$config" "$backup/original"

change_config() {
    sed "$1" "$backup/original" > "$backup/edited"
    cmp -s "$backup/original" "$backup/edited" && die "Expected the original project config."
    changed=1
    cat "$backup/edited" > "$config"
    grep -E 'http_listen|rate_limit' "$config"
    dc restart proxy
}

# One curl invocation per check. Keep headers and body separate for assertions.
request() {
    local client=$1 url=$2 status=$3
    shift 3
    local raw
    raw=$(dc exec -T "$client" curl -sS -i --max-time 10 "$@" "$url")
    [[ "$raw" == *$'\r\n\r\n'* ]] || die "Missing HTTP header boundary"
    headers=${raw%%$'\r\n\r\n'*}
    headers=${headers//$'\r'/}
    body=${raw#*$'\r\n\r\n'}
    printf '%s\n%s\n' "${headers%%$'\n'*}" "$body"
    [[ "$headers" == "HTTP/1.1 $status "* ]] || die "Expected HTTP $status"
    id=$(awk 'tolower($1)=="x-request-id:" {print $2}' <<<"$headers")
    [[ -n "$id" ]] || die "No request ID"
}
header() { grep -Fxiq -- "$1" <<<"$headers" || die "Missing header $1"; }
page() {
    request "$1" "$2" 200
    header "X-Frontend: $3"
    [[ "$body" == "<h1>$3</h1><p>shared-backend</p>" ]] || die "Expected $3 and shared backend"
}
ready() {
    local tries
    for tries in {1..30}; do
        if docker compose exec -T client1 curl -fsS --max-time 2 "$shop/" 2>/dev/null |
            grep -q '<h1>front1</h1>'; then return; fi
        sleep 1
    done
    die "Stack did not become ready. See docker compose logs"
}

scene1() {
    dc up --build -d
    dc ps
    ready
    page client1 "$shop/" front1
    local before
    before=$(docker compose ps -q proxy)
    change_config 's/"http_listen": ":8080"/"http_listen": ":8081"/'
    page client1 http://shop.test:8081/ front1
    if dc exec -T client1 curl -s --max-time 3 "$shop/"; then
        die "Old port is still open"
    else
        [[ $? -eq 7 ]] || die "Old port check did not get a connection failure"
        echo "8080 refused the connection"
    fi
    [[ "$before" == "$(docker compose ps -q proxy)" ]] || die "Proxy container was replaced"
    echo "Same container before and after restart: ${before:0:12}"
    restore_config
}
scene2() {
    page client1 "$shop/" front1
    page client1 http://news.test:8080/ front2
    page client1 "$shop/other" front2
    page client1 "$shop/echo" front2
    request client1 "$shop/missing" 404
}
scene3() {
    local payload='phase1-bytes'
    request client1 "$shop/echo" 201 -H "Content-Length: ${#payload}" --data-binary "$payload"
    echo "$headers"
    header 'X-Frontend: front1'
    header 'X-Backend: backend'
    header "X-Received-Bytes: ${#payload}"
    header "Content-Length: ${#payload}"
    [[ "$body" == "$payload" ]] || die "Echo differs from request"
}
scene4() {
    request client1 "$shop/headers" 200 -H 'Connection: X-Test' -H 'X-Test: request' -H 'X-Keep: request'
    echo "--- Response headers ---"
    echo "$headers"
    grep -Fxq 'x-test=absent' <<<"$body" || die "X-Test reached the frontend"
    grep -Fxq 'connection=close' <<<"$body" || die "Connection option reached the frontend"
    grep -Fxq 'x-keep=request' <<<"$body" || die "Request control field lost"
    header 'X-Keep: response'
    header 'Connection: close'
    if grep -Eiq '^(x-test:|connection:.*x-test)' <<<"$headers"; then die "X-Test leaked back"; fi
    echo "--- What front1 sent before filtering ---"
    dc logs --no-color front1 | grep -F "$id sending Connection: X-Test, X-Test: response"
}
scene5() {
    local front
    for front in front1 front2 front1 front2; do page client1 "$shop/pool" "$front"; done
}
scene6() {
    change_config 's/"requests": 60/"requests": 3/'
    date -u
    for i in 1 2 3; do page client1 "$shop/" front1; done
    request client1 "$shop/" 429
    page client2 "$shop/" front1
    echo "Waiting 61 seconds for the real fixed window to expire. No restart."
    sleep 61
    date -u
    page client1 "$shop/" front1
    restore_config
}
scene7() {
    local host reply pid
    # SSH blocks on read until the HTTP response has been verified.
    coproc SESSION { dc exec -T client1 ssh -o BatchMode=yes -o ConnectTimeout=8 \
        -p 2222 user@proxy 'hostname; read -r line && echo "SSH reply: $line"'; }
    pid=$SESSION_PID
    read -r -t 12 -u "${SESSION[0]}" host || die "SSH did not return a hostname"
    echo "SSH hostname: $host (session open)"
    [[ "$host" == ssh-target ]] || die "Wrong SSH server"
    page client2 "$shop/other" front2
    echo after-http >&"${SESSION[1]}"
    read -r -t 8 -u "${SESSION[0]}" reply || die "SSH session ended too early"
    echo "$reply"
    [[ "$reply" == 'SSH reply: after-http' ]] || die "SSH reply mismatch"
    wait "$pid"
}
scene8() {
    page client1 "$shop/" front1
    stopped=1
    dc stop -t 1 front1
    request client1 "$shop/" 502
    page client1 "$shop/other" front2
    dc start front1
    ready
    stopped=0
    page client1 "$shop/" front1
}
scene9() {
    request client1 "$shop/?demo=log" 200
    echo "X-Request-ID: $id"
    local trace
    trace=$(dc exec -T proxy grep -F "id=$id " logs/proxy.log)
    echo "$trace"
    grep -Fq 'event=received' <<<"$trace" || die "No receive log"
    grep -Fq 'event=forward upstream=front1:3000' <<<"$trace" || die "No forwarding log"
    grep -Fq 'event=done' <<<"$trace" && grep -Fq 'target="/?demo=log" upstream=front1:3000 status=200 bytes=37' <<<"$trace" || die "No matching success record"
}

titles=('' 'Startup and port change' 'Host, path and method routing' 'POST and response bytes'
    'Connection options in both directions' 'Round robin' 'Per-IP fixed window'
    'SSH and concurrent HTTP' 'One upstream down' 'Correlate the saved log')
for n in {1..9}; do
    if [[ "$mode" == [1-9] && "$mode" != "$n" ]]; then continue; fi
    printf '\n=== %d / 9   %s ===\n' "$n" "${titles[n]}"
    if [[ "$mode" == guided ]]; then read -r -p 'Press Enter to run this scene... ' _; fi
    "scene$n" </dev/null
    echo "PASS  $n / 9"
done
