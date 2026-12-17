#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export CGO_ENABLED=0 GOWORK=off
[[ "$(go env GOOS GOARCH | paste -sd-)" == linux-amd64 ]]
mkdir -p dist
go mod download
go mod verify
plugin=$(go list -mod=readonly -m -f '{{.Dir}}' github.com/egoist/mygo)/plugins/terminal/mygo-plugin.json
python3 - "$plugin" <<'PY'
import hashlib,json,pathlib,sys,urllib.request
lib=json.loads(pathlib.Path(sys.argv[1]).read_text())["libraries"][0]["files"]["linux-amd64"]
out=pathlib.Path("dist/libghostty-vt.so")
if lib["name"]!=out.name or "/libghostty-vt-befcdfd2c3a1/" not in lib["url"]:
    raise SystemExit("Unexpected native plugin version")
def valid(data):
    return hashlib.sha256(data).hexdigest()==lib["sha256"]
if not out.exists() or not valid(out.read_bytes()):
    with urllib.request.urlopen(lib["url"],timeout=60) as stream:
        data=stream.read()
    if not valid(data):
        raise SystemExit("Native plugin checksum mismatch")
    tmp=out.with_suffix(".part")
    tmp.write_bytes(data)
    tmp.replace(out)
print(lib["sha256"],out)
PY
go build -mod=readonly -trimpath -tags mygo_noinspector -ldflags='-s -w' -o dist/hoptern ./cmd/hoptern
go version -m dist/hoptern
(cd dist && sha256sum hoptern libghostty-vt.so > SHA256SUMS && sha256sum -c SHA256SUMS)
