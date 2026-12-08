#!/usr/bin/env bash
#
# Runs TestServerStartupWithShardManager against a real Shard Manager.
#
# Starts etcd and a Shard Manager server built from the shard-manager version
# pinned in go.mod, runs the test with SHARD_MANAGER=1 and stops both again.
# Needs Go, curl, and the local ports in PORTS below free. Runs on Linux, and
# on macOS with ETCD_SHA256 set.

set -euo pipefail

readonly DEFAULT_ETCD_VERSION="v3.6.15"
readonly ETCD_VERSION="${ETCD_VERSION:-${DEFAULT_ETCD_VERSION}}"
readonly SHARD_MANAGER_MODULE="github.com/cadence-workflow/shard-manager"
readonly SHARD_MANAGER_REPO="https://github.com/cadence-workflow/shard-manager"
readonly SHARD_MANAGER_ADDRESS="127.0.0.1:7943"
readonly SHARD_MANAGER_NAMESPACE="cadence-matching-dev"
# etcd (2379, 2380), Shard Manager (7942 pprof, 7943 gRPC) and the Cadence
# services in config/development.yaml (RPC, gRPC and pprof ports).
readonly PORTS=(2379 2380 7942 7943 7833 7834 7835 7933 7934 7935 7936 7937 7938 7939 7940)

work_dir=""
etcd_pid=""
shard_manager_pid=""
test_pid=""

# Stops a process and its process group, and kills it if it has not exited
# after 10 seconds.
stop_process() {
  local pid="$1"
  local i
  if [[ -z "${pid}" ]] || ! kill -0 "${pid}" 2>/dev/null; then
    return 0
  fi
  kill -TERM -- "-${pid}" 2>/dev/null || kill -TERM "${pid}" 2>/dev/null || true
  for ((i = 0; i < 20; i++)); do
    kill -0 "${pid}" 2>/dev/null || break
    sleep 0.5
  done
  kill -KILL -- "-${pid}" 2>/dev/null || kill -KILL "${pid}" 2>/dev/null || true
  wait "${pid}" 2>/dev/null || true
}

cleanup() {
  stop_process "${test_pid}"
  stop_process "${shard_manager_pid}"
  stop_process "${etcd_pid}"
  if [[ -n "${work_dir}" ]]; then
    rm -rf "${work_dir}"
  fi
}

print_logs() {
  local log
  for log in "${work_dir}"/*.log; do
    echo "--- last lines of ${log##*/}"
    tail -n 50 "${log}" || true
  done
}

fail() {
  echo "$*" >&2
  print_logs
  exit 1
}

check_ports_free() {
  local port
  for port in "${PORTS[@]}"; do
    if (exec 3<>"/dev/tcp/127.0.0.1/${port}") 2>/dev/null; then
      echo "port ${port} is already in use; stop whatever listens on it and retry" >&2
      exit 1
    fi
  done
}

# Waits up to 60 seconds for a check to pass while the process stays alive.
wait_until_ready() {
  local name="$1"
  local pid="$2"
  shift 2
  local i
  for ((i = 0; i < 60; i++)); do
    if ! kill -0 "${pid}" 2>/dev/null; then
      fail "${name} exited during startup"
    fi
    if "$@" >/dev/null 2>&1; then
      echo "${name} is ready"
      return 0
    fi
    sleep 1
  done
  fail "${name} was not ready after 60 seconds"
}

sha256() {
  if command -v sha256sum >/dev/null; then
    sha256sum "$1" | cut -d ' ' -f 1
  else
    shasum -a 256 "$1" | cut -d ' ' -f 1
  fi
}

# Prints the SHA-256 the etcd archive must have, from ETCD_SHA256 or, for the
# default version, from the digests published in the release's SHA256SUMS.
etcd_digest() {
  local name="$1"
  if [[ -n "${ETCD_SHA256:-}" ]]; then
    echo "${ETCD_SHA256}"
    return 0
  fi
  if [[ "${ETCD_VERSION}" != "${DEFAULT_ETCD_VERSION}" ]]; then
    echo "set ETCD_SHA256 to the SHA-256 of ${name} when overriding ETCD_VERSION" >&2
    return 1
  fi
  case "${name}" in
    etcd-v3.6.15-linux-amd64.tar.gz) echo "b51d86e6bff2168de5ba8cd631c0fe6c785c7a1b32b083079f5677d6b7e2772c" ;;
    etcd-v3.6.15-linux-arm64.tar.gz) echo "567d9b8fa9e75b349600d2b64ef9bf6bc6d512cea75a2ce1c39b1b3046131244" ;;
    *)
      echo "no pinned SHA-256 for ${name}; set ETCD_SHA256" >&2
      return 1
      ;;
  esac
}

download_etcd() {
  local os arch name archive digest
  os="$(go env GOOS)"
  arch="$(go env GOARCH)"
  name="etcd-${ETCD_VERSION}-${os}-${arch}"
  if [[ "${os}" == "darwin" ]]; then
    archive="${name}.zip"
  else
    archive="${name}.tar.gz"
  fi
  digest="$(etcd_digest "${archive}")"
  curl -fsSL -o "${work_dir}/${archive}" \
    "https://github.com/etcd-io/etcd/releases/download/${ETCD_VERSION}/${archive}"
  if [[ "$(sha256 "${work_dir}/${archive}")" != "${digest}" ]]; then
    echo "SHA-256 of ${archive} does not match ${digest}" >&2
    exit 1
  fi
  if [[ "${os}" == "darwin" ]]; then
    unzip -q "${work_dir}/${archive}" -d "${work_dir}"
  else
    tar -xzf "${work_dir}/${archive}" -C "${work_dir}"
  fi
  mv "${work_dir}/${name}/etcd" "${work_dir}/etcd"
}

# Prints the git ref of the shard-manager version in go.mod: the commit of a
# pseudo-version, or a release tag.
shard_manager_ref() {
  local replace version
  replace="$(go list -m -f '{{if .Replace}}{{.Replace}}{{end}}' "${SHARD_MANAGER_MODULE}")"
  if [[ -n "${replace}" ]]; then
    echo "go.mod replaces ${SHARD_MANAGER_MODULE} with ${replace}; remove the replace to run this script" >&2
    return 1
  fi
  version="$(go list -m -f '{{.Version}}' "${SHARD_MANAGER_MODULE}")"
  if [[ "${version}" =~ -[0-9]{14}-([0-9a-f]{12})$ ]]; then
    echo "${BASH_REMATCH[1]}"
  elif [[ "${version}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "${version}"
  else
    echo "cannot find the shard-manager source for version ${version}" >&2
    return 1
  fi
}

# Builds the Shard Manager server and smctl at the version go.mod pins, so the
# server's API matches the client code Cadence is built with.
build_shard_manager() {
  local ref
  ref="$(shard_manager_ref)"
  echo "building Shard Manager at ${ref}"
  mkdir "${work_dir}/shard-manager"
  curl -fsSL -o "${work_dir}/shard-manager.tar.gz" "${SHARD_MANAGER_REPO}/archive/${ref}.tar.gz"
  tar -xzf "${work_dir}/shard-manager.tar.gz" --strip-components 1 -C "${work_dir}/shard-manager"
  (cd "${work_dir}/shard-manager/cmd/server" && go build -o "${work_dir}/shard-manager-server" .)
  (cd "${work_dir}/shard-manager" && go build -o "${work_dir}/smctl" ./cmd/smctl)
}

etcd_healthy() {
  curl -fsS http://127.0.0.1:2379/health | grep -q '"health":"true"'
}

shard_manager_ready() {
  "${work_dir}/smctl" --address "${SHARD_MANAGER_ADDRESS}" namespace list \
    | grep -q "${SHARD_MANAGER_NAMESPACE}"
}

main() {
  cd "$(git rev-parse --show-toplevel)"
  check_ports_free
  work_dir="$(mktemp -d)"
  trap cleanup EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  # Give each background process its own process group, so stopping it also
  # stops its children, such as the test binary go test runs.
  set -m

  download_etcd
  build_shard_manager

  "${work_dir}/etcd" --data-dir "${work_dir}/etcd-data" \
    --listen-client-urls http://127.0.0.1:2379 --advertise-client-urls http://127.0.0.1:2379 \
    --listen-peer-urls http://127.0.0.1:2380 >"${work_dir}/etcd.log" 2>&1 &
  etcd_pid="$!"
  wait_until_ready etcd "${etcd_pid}" etcd_healthy

  # Shard Manager's development config listens on 127.0.0.1:7943, which
  # config/development.yaml points to.
  (cd "${work_dir}/shard-manager" \
    && ETCD_ENDPOINTS="127.0.0.1:2379" BIND_ON_LOCALHOST=true \
      exec "${work_dir}/shard-manager-server" start --services shard-distributor) \
    >"${work_dir}/shard-manager.log" 2>&1 &
  shard_manager_pid="$!"
  wait_until_ready "Shard Manager" "${shard_manager_pid}" shard_manager_ready

  # Run the test in the background and wait for it, so a signal stops the
  # script right away instead of after the test.
  SHARD_MANAGER=1 go test -timeout 15m -count 1 -v \
    -run '^TestServerStartupWithShardManager$' ./cmd/server/cadence/ &
  test_pid="$!"
  if ! wait "${test_pid}"; then
    test_pid=""
    fail "TestServerStartupWithShardManager failed"
  fi
  test_pid=""
}

main "$@"
