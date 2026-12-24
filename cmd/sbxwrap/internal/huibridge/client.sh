#!/bin/bash
# Written by `sbxwrap <agent> --hui` on every launch; edits are lost.
set -euo pipefail

usage() {
  cat <<'USAGE'
usage: hui targets
       hui spawn --dir DIR --title TEXT [--agent claude] [--worktree BRANCH] --prompt-file FILE
       hui wait ID

Ask the person at the host to start another sandboxed agent in hui.

  targets   list the directories a worker can be started in
  spawn     ask for a worker. DIR is one of the targets: its path or its name.
            FILE holds the worker's instructions ("-" reads stdin); the worker
            sees nothing of this conversation. --worktree runs it in a git
            worktree for BRANCH, which this session's own directory requires.
  wait      wait again for the answer to request ID

Every worker is shown to the person, who starts or refuses it.
exit status: 0 started, 3 refused by the person, 75 no answer yet (use wait), 1 failed, 2 usage
USAGE
}

fail() { echo "hui: $1" >&2; exit "${2:-1}"; }

# Prints the body; a status other than 2xx is a failure carrying it.
call() {
  local out code
  out=$(curl -sS --max-time 40 -H "X-Sbxwrap-Hui-Token: $HUI_TOKEN" -w '\n%{http_code}' "$@") ||
    fail "cannot reach sbxwrap on the host; is this session still the one started with --hui?"
  code=${out##*$'\n'}
  out=${out%$'\n'*}
  case $code in
    2??) printf '%s\n' "${out%$'\n'}" ;;
    *) fail "${out%$'\n'}" ;;
  esac
}

wait_for() {
  local id=$1 answer deadline=$((SECONDS + 80))
  while ((SECONDS < deadline)); do
    answer=$(call "$HUI_URL/v1/requests/$id?wait=20")
    case $answer in
      pending*) ;;
      launched*) echo "started: ${answer#launched }"; exit 0 ;;
      denied*) fail "${answer#denied }" 3 ;;
      *) fail "${answer#failed }" ;;
    esac
  done
  echo "no answer yet; run: hui wait $id" >&2
  exit 75
}

command=${1:-}
[ $# -gt 0 ] && shift
case $command in
  -h | --help | help) usage; exit 0 ;;
  targets | spawn | wait) ;;
  *) usage >&2; exit 2 ;;
esac

conf=$HOME/.config/sbxwrap/hui.env
[ -r "$conf" ] || fail "this sandbox was not launched with --hui"
. "$conf"

case $command in
  targets) call "$HUI_URL/v1/targets" ;;
  wait)
    [[ ${1:-} =~ ^[0-9]+$ ]] || fail "wait needs a request ID" 2
    wait_for "$1"
    ;;
  spawn)
    dir= title= agent=claude worktree= file=
    while [ $# -gt 0 ]; do
      [ $# -ge 2 ] || fail "$1 needs a value" 2
      case $1 in
        --dir) dir=$2 ;;
        --title) title=$2 ;;
        --agent) agent=$2 ;;
        --worktree) worktree=$2 ;;
        --prompt-file) file=$2 ;;
        *) fail "unknown option: $1" 2 ;;
      esac
      shift 2
    done
    { [ -n "$dir" ] && [ -n "$title" ] && [ -n "$file" ]; } || fail "spawn needs --dir, --title and --prompt-file" 2
    [ "$file" = - ] || [ -r "$file" ] || fail "cannot read $file"
    prompt=$(cat -- "$file")
    id=$(printf '%s' "$prompt" | call "$HUI_URL/v1/spawn" \
      --data-urlencode "dir=$dir" --data-urlencode "title=$title" --data-urlencode "agent=$agent" \
      --data-urlencode "worktree=$worktree" --data-urlencode "prompt@-")
    echo "request $id is waiting for an answer in hui" >&2
    wait_for "$id"
    ;;
esac
