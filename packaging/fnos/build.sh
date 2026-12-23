#!/usr/bin/env bash
# 把 dist/ 下的 linux 二进制打成飞牛 fnOS 的 fPK。
# 需要先执行 make cross 生成 dist/apphub-linux-{amd64,arm64}，并保证 fnpack 在 PATH 中。
set -euo pipefail

SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "${SRC}/../.." && pwd)"

APPNAME="${APPNAME:-tv-hub}"
VERSION="${VERSION:-0.1.0}"
SIGN="${SIGN:-0}"
OUT="${OUT:-${ROOT}/dist/fnos}"
WORK="${ROOT}/.cache/fnos"
ADB_CACHE="${ADB_CACHE:-${ROOT}/.cache/fnos-adb}"

if ! command -v fnpack >/dev/null 2>&1; then
    echo "缺少 fnpack：请先安装飞牛 fnpack 并确保它在 PATH 中" >&2
    exit 1
fi

if [ ! -x "${ADB_CACHE}/out/amd64/adb" ] || [ ! -x "${ADB_CACHE}/out/arm64/adb" ]; then
    CACHE="${ADB_CACHE}" "${SRC}/fetch-adb.sh"
fi

build_one() {
    local platform="$1" goarch="$2"
    local bin="${ROOT}/dist/apphub-linux-${goarch}"
    if [ ! -x "${bin}" ]; then
        echo "缺少 ${bin}，请先执行 make cross" >&2
        return 1
    fi
    if [ ! -x "${ADB_CACHE}/out/${goarch}/adb" ]; then
        echo "缺少 adb (${goarch})，请先执行 ${SRC}/fetch-adb.sh" >&2
        return 1
    fi

    local workdir="${WORK}/${platform}"
    local pkg="${workdir}/${APPNAME}"
    rm -rf "${workdir}"
    mkdir -p "${pkg}/app/server"
    cp -a "${SRC}/common/." "${pkg}/"
    install -m 0755 "${bin}" "${pkg}/app/server/tvhub"
    install -m 0755 "${ADB_CACHE}/out/${goarch}/adb" "${pkg}/app/server/adb"
    mkdir -p "${pkg}/app/server/lib"
    cp -a "${ADB_CACHE}/out/${goarch}/lib/." "${pkg}/app/server/lib/"

    sed -e "s|__APPNAME__|${APPNAME}|g" \
        -e "s|__VERSION__|${VERSION}|g" \
        -e "s|__PLATFORM__|${platform}|g" \
        "${SRC}/manifest.tpl" > "${pkg}/manifest"
    for f in "${pkg}/config/resource" "${pkg}/app/ui/config" "${pkg}/cmd/main"; do
        sed -i "s|__APPNAME__|${APPNAME}|g" "${f}"
    done
    chmod 0755 "${pkg}/cmd/"*

    local flags=(--nosign)
    if [ "${SIGN}" = "1" ]; then
        flags=()
    fi

    echo "=== building ${platform} (${goarch}) ==="
    (cd "${workdir}" && fnpack build "${flags[@]}" -d "${pkg}")

    local fpk
    fpk="$(ls -1 "${workdir}"/*.fpk | head -n 1)"
    mkdir -p "${OUT}"
    mv "${fpk}" "${OUT}/${APPNAME}_${VERSION}_${platform}.fpk"
    echo "-> ${OUT}/${APPNAME}_${VERSION}_${platform}.fpk"
}

build_one x86 amd64
build_one arm arm64
