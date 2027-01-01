#!/bin/sh
# Build the optional DaeStudio variant separately from the official dae bundles.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
out=$(mkdir -p "$1" && cd "$1" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
src="$tmp/dae-full-src.tar.xz"
if [ -n "${DAE_SOURCE_ARCHIVE:-}" ]; then
    cp "$DAE_SOURCE_ARCHIVE" "$src"
else
    curl -fLsS --retry 3 --max-time 360 https://github.com/daeuniverse/dae/releases/download/v2.1.3/dae-full-src.tar.xz -o "$src"
fi
echo "36c5ec1c05c229cf5735d1368eec4940890f830e5b757b046140c7bc9abd077c  $src" | sha256sum -c -
mkdir "$tmp/source"
cd "$tmp/source"
tar -xJf "$src"
patch --batch --fuzz=0 -p1 < "$here/dae-v2.1.3.patch"
export CGO_ENABLED=0 GOMODCACHE="$PWD/go-mod" GOPROXY=off GOTOOLCHAIN=local
export VERSION=v2.1.3-daestudio.1
go mod verify
# The full release already contains both header submodules.
touch .gitmodules.d.mk control/kern/headers trace/kern/headers
export GOEXPERIMENT="$(make -s print-goexperiment)"
export CLANG="${CLANG:-clang}" STRIP="${STRIP:-llvm-strip}"
"$CLANG" --version
# Ubuntu may only provide a version-suffixed LLVM tool. Let the upstream
# Makefile select bpf2go's supported -no-strip mode if neither name exists.
if ! command -v "$STRIP" >/dev/null 2>&1; then
    tool=$("$CLANG" --print-prog-name=llvm-strip)
    major=$("$CLANG" -dumpversion | cut -d. -f1)
    if [ -x "$tool" ]; then
        STRIP="$tool"
    elif command -v "llvm-strip-$major" >/dev/null 2>&1; then
        STRIP="llvm-strip-$major"
    fi
fi
# The archive contains the actual modified code, upstream licenses and headers.
# Rebuilding uses the pinned official archive with its offline Go module cache.
mkdir "$tmp/rebuild"
cp "$here/README.md" "$here/build.sh" "$here/dae-v2.1.3.patch" "$tmp/rebuild/"
tar -czf "$tmp/rebuild/source.tar.gz" --exclude=./go-mod .
for arch in amd64 arm64; do
    label=$arch
    if [ "$arch" = amd64 ]; then label=x86_64; fi
    dir="$tmp/usage-core-$label"
    mkdir "$dir"
    GOARCH=$arch OUTPUT="$dir/dae" make dae
    go version -m "$dir/dae" | grep -F "GOARCH=$arch"
    go version -m "$dir/dae" | grep -F -- '-tags=trace'
    if [ "$arch" = "$(go env GOHOSTARCH)" ]; then
        "$dir/dae" --version | grep -F "dae version $VERSION"
        go test -tags=trace ./cmd ./component/nativeapi ./control -run '^Test(DaeStudio.*|CounterRegistryRetainsByNameAcrossGenerations|TrafficRecordersForAttributeToOutbound|OutboundDialErrorsExcludeBlock|EstablishedFlowSnapshotCarriesCounters|ProjectOutboundCountersOmitsBlock|AttributeDirectStatsDisabledIsNoop|MergeDirectStatsCountersAddsToDirectRow|RuntimeDirectStats|RuntimeOutbounds|Authentication|HostOriginAndPreflight|DirectStatsCounterValueLayout|DirectStatsObjectHasNoNATReverseMap)$' -count=1 -v
        for direct in true false; do
            cat > "$tmp/check.dae" <<EOF
global {
    lan_interface: eth0
}
routing {
    fallback: direct
}
api {
    enabled: true
    listen: '127.0.0.1:19527'
    secret: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
    config_write: false
    direct_stats: $direct
}
EOF
            chmod 600 "$tmp/check.dae"
            "$dir/dae" validate -c "$tmp/check.dae"
        done
    fi
    cp LICENSE "$here/README.md" "$dir/"
    cp -R "$tmp/rebuild" "$dir/"
    (cd "$dir" && sha256sum dae > SHA256SUMS)
    tar -C "$tmp" -czf "$out/daed-next-offline-usage-core-$label.tar.gz" "usage-core-$label"
done
