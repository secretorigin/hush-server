#!/bin/sh
set -eu
cd "$(dirname "$0")"
umask 077
for tool in docker openssl curl; do
  command -v "$tool" >/dev/null || { echo "Нужен $tool" >&2; exit 1; }
done
docker compose version >/dev/null
docker info >/dev/null
unset ECHO_TOKEN READ_TOKEN WRITE_TOKEN ASR_URL ASR_URL_RU ASR_URL_EN ASR_URL_DE SUMMARY_URL RAG_URL WORKER_TOKEN MCP_ORIGIN PORT ASR_MODEL COMPOSE_FILE COMPOSE_PROFILES ECHO_DB_PASSWORD
if [ ! -e .env ]; then
  owner=$(openssl rand -hex 32)
  reader=$(openssl rand -hex 32)
  writer=$(openssl rand -hex 32)
  (set -C; printf 'ECHO_TOKEN=%s\nREAD_TOKEN=%s\nWRITE_TOKEN=%s\nPORT=17860\nASR_MODEL=base\n' "$owner" "$reader" "$writer" > .env)
fi
[ -f .env ] && [ ! -L .env ] || exit 1
chmod 600 .env
port=$(sed -n 's/^PORT=//p' .env)
case "$port" in ''|*[!0-9]*) echo 'Проверьте PORT в .env'; exit 1;; esac
dc() { docker compose --env-file .env --profile local "$@"; }
dc config -q
dc up -d --build
echo "Проверяю API и загрузку Whisper. Первый запуск может занять несколько минут."
for i in $(seq 1 120); do
  if [ "$(curl --noproxy '*' --max-time 3 -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/v1/notes" || true)" = 401 ] &&
    dc exec -T whisper python3 -c 'import urllib.request; urllib.request.urlopen("http://127.0.0.1:9000/health",timeout=4)' >/dev/null 2>&1; then
    echo "API доступен на http://127.0.0.1:$port. Whisper ответил на /health."
    echo "Для iPhone нужен HTTPS-адрес и ECHO_TOKEN из .env. См. README.md."
    exit 0
  fi
  sleep 5
done
echo 'Проверьте docker compose --profile local logs --tail 30' >&2
exit 1
