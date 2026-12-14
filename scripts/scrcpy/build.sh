#!/usr/bin/env bash
# Build the Batter variant of scrcpy-server from pinned Apache-2.0 sources.
# Run on Linux x86_64 with JDK 21, curl, unzip and patch.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
output=$(realpath -m "${1:-bin/scrcpy-server}")
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"

fetch() {
    local name=$1 hash=$2 url=$3
    if [[ -n "${SCRCPY_DOWNLOADS:-}" ]]; then
        cp "$SCRCPY_DOWNLOADS/$name" "$name"
    else
        curl --fail --location --silent --show-error --retry 3 "$url" -o "$name"
    fi
    echo "$hash  $name" | sha256sum --check -
}

fetch source.tar.gz a24b996ac23d0f674d3237c00b39a97829d8acbe9e1657a6c216fd51ea488ee5 \
    https://codeload.github.com/Genymobile/scrcpy/tar.gz/refs/tags/v5.0.1
fetch platform.zip 37607369a28c5b640b3a7998868d45898ebcb777565a0e85f9acf36f29631d2e \
    https://dl.google.com/android/repository/platform-36_r02.zip
fetch tools.zip 5d9ac77fb6ff43d9da518a337b4fcf8f9097113df531d99ccefe80ef7ce8250b \
    https://dl.google.com/android/repository/build-tools_r36_linux.zip

tar -xzf source.tar.gz
mkdir -p sdk/build-tools sdk/platforms
unzip -q platform.zip -d sdk/platforms
unzip -q tools.zip -d sdk/build-tools
mv sdk/build-tools/android-16 sdk/build-tools/36.0.0
cd scrcpy-5.0.1/server
patch --batch --fuzz=0 -p1 < "$here/live-rate.patch"
ANDROID_HOME="$work/sdk" BUILD_DIR="$work/out" bash ./build_without_gradle.sh

# Ship the upstream license and identify the modified artifact.
cd "$work"
mkdir -p META-INF
cp scrcpy-5.0.1/LICENSE META-INF/LICENSE
echo 'scrcpy-server 5.0.1 modified by Batter for live video bitrate and sync frame requests.' > META-INF/BATTER
jar uf out/scrcpy-server META-INF/LICENSE META-INF/BATTER
unzip -tq out/scrcpy-server
install -Dm644 out/scrcpy-server "$output"
