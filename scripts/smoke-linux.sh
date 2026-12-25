#!/usr/bin/env bash
# Test in a private dpkg root and virtual desktop. Never change the host install.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(<VERSION)
packages="$PWD/artifacts/linux"
deb="$packages/hoptern_${version}_amd64.deb"
folder="hoptern-$version-linux-amd64"
mkdir -p .build
work=$(mktemp -d "$PWD/.build/linux-package.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
root="$work/system"
mkdir -p "$root/var/lib/dpkg" "$work/home" "$work/cwd"
go build -tags mygo_noinspector -o "$work/fixture" scripts/smoke_data.go
export HOME="$work/home" XDG_CONFIG_HOME="$work/home/config" XDG_DATA_HOME="$work/home/data"
export XDG_CACHE_HOME="$work/home/cache" XDG_RUNTIME_DIR="$work/runtime"
mkdir -m 700 "$XDG_RUNTIME_DIR"
unset MYGO_GHOSTTY_VT SSH_AUTH_SOCK WAYLAND_DISPLAY
cd "$work/cwd"

# Only this package is registered in the scratch database. GTK and libc are
# provided by the running system and exercised by the actual GUI launches.
export FAKEROOTDONTTRYCHOWN=1
install_deb() {
    fakeroot dpkg --root="$root" --log="$work/dpkg.log" --ignore-depends=libgtk-4-1,libc6 --install "$1"
}
fixture() {
    "$work/fixture" "$1" "$XDG_CONFIG_HOME/hoptern" "$XDG_DATA_HOME/hoptern"
}
# Exercise an upgrade from an earlier package revision with the same payload.
dpkg-deb -R "$deb" "$work/previous"
sed -i 's/^Version:.*/Version: 0.0.0~smoke/' "$work/previous/DEBIAN/control"
dpkg-deb -Zgzip --root-owner-group --build "$work/previous" "$work/previous.deb"
install_deb "$work/previous.deb"
fixture seed
install_deb "$deb"
fixture check
desktop-file-validate "$root/usr/share/applications/hoptern.desktop"
tar -xzf "$packages/$folder.tar.gz" -C "$work"
test "$(<"$work/$folder/hoptern.package")" = portable
test "$(<"$root/usr/lib/hoptern/hoptern.package")" = installed
cmp "$work/$folder/hoptern" "$root/usr/lib/hoptern/hoptern"
for path in "$work/$folder" "$root/usr/lib/hoptern"; do
    grep -Eq '^[0-9a-f]{64}  hoptern\.package$' "$path/SHA256SUMS"
    (cd "$path" && sha256sum -c SHA256SUMS)
done
# Use fresh profiles for window-close checks (pending work prompts on exit).
xvfb-run -a dbus-run-session -- bash -euo pipefail -s -- "$work" "$folder" "$version" <<'DESKTOP'
export GDK_BACKEND=x11 GSK_RENDERER=cairo GTK_A11Y=none
xfwm4 --compositor=off &
wm=$!
trap 'kill "$wm" 2>/dev/null || true; wait "$wm" || true' EXIT
timeout 10 bash -c 'until xdotool getactivewindow >/dev/null 2>&1 || xprop -root _NET_SUPPORTING_WM_CHECK | grep -q "window id"; do sleep .1; done'
for exe in "$1/system/usr/bin/hoptern" "$1/$2/hoptern"; do
    user=$(mktemp -d "$1/launch.XXXXXXXX")
    export HOME="$user" XDG_CONFIG_HOME="$user/config" XDG_DATA_HOME="$user/data" XDG_CACHE_HOME="$user/cache"
    mkdir -p "$XDG_DATA_HOME/hoptern"
    echo '{"automatic":false}' > "$XDG_DATA_HOME/hoptern/updates.json"
    "$exe" &
    pid=$!
    window=$(timeout 25 xdotool search --sync --all --onlyvisible --pid "$pid" --name '^Hoptern$' | head -1)
    grep -Fq "$(dirname "$(realpath "$exe")")/libghostty-vt.so" "/proc/$pid/maps"
    timeout 10 xdotool windowactivate --sync "$window"
    xdotool key alt+F4
    timeout 15 tail --pid="$pid" -f /dev/null
    wait "$pid"
    grep -Fq " $3 linux exit" "$XDG_DATA_HOME/hoptern/logs/application.log"
done
DESKTOP
fakeroot dpkg --root="$root" --log="$work/dpkg.log" --remove hoptern
test ! -e "$root/usr/bin/hoptern"
test ! -L "$root/usr/bin/hoptern"
test ! -e "$root/usr/lib/hoptern"
fixture check
