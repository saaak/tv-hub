#!/usr/bin/env bash
# 为 fnOS 原生包准备 adb 二进制及其缺失的共享库。
# fnOS 基底是 Debian 12，这里从 Debian bookworm / bookworm-backports 取固定的
# android-tools 版本，只附带 fnOS 基底通常没有的库（安卓库、libprotobuf 等），
# 其余 glibc / libstdc++ / libudev 依赖由系统提供。
set -euo pipefail

SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "${SRC}/../.." && pwd)"
CACHE="${CACHE:-${ROOT}/.cache/fnos-adb}"
OUT="${OUT:-${CACHE}/out}"
BASE_URL="${BASE_URL:-https://deb.debian.org/debian}"

# 格式：URL 路径（不含 _<arch>.deb）|amd64 sha256|arm64 sha256
PACKAGES=(
    "pool/main/a/android-platform-tools/adb_34.0.5-12~bpo12+1|f283289aa7a50cbd692fd5dd66f3ad28c467fb2a460624267061e7a740f1e594|16caa735f48a68298c5db7144ffb1d5a61141198227a701dbbe29e7cec101ade"
    "pool/main/a/android-platform-tools/android-libbase_34.0.5-12~bpo12+1|eea8bd26bbfe7c720f312fa9cb54bcdd5c31edda2277e9c5ffbb3611b20d6cd6|f95ea126b1ef742fdbd468e31c57456fcd01415abf1ae4f14cf3f2280a10d6ce"
    "pool/main/a/android-platform-external-boringssl/android-libboringssl_14.0.0+r45-2~bpo12+1|e9634a0990aa4b50cb4102d259bb692b996b4bfd62a3f87d4a9d38a70eeed8e9|291ee3ba39778275d44ee6e30a094802ae1fa837bd4571c00de809c9e983aabe"
    "pool/main/a/android-platform-tools/android-libcutils_34.0.5-12~bpo12+1|c11dae3ded2fae22b33458ccc80b45fad7aa1913d295443d6553b37958282c99|fd6785bd0c24e255c9af690f9cd47f3857f2e393977c59431de63ed2698d6e57"
    "pool/main/a/android-platform-tools/android-liblog_34.0.5-12~bpo12+1|0cf8ff85d342d120ac2e5d000d1f9b045ae7f83661e7a5004f6ab3a2299565a1|18884bc1345776835c210b2b65e30826fb76e11241df7e3dbd7224293f9f789f"
    "pool/main/a/android-platform-tools/android-libziparchive_34.0.5-12~bpo12+1|126c580ad8695ed2becc2929fd951a75a66a53d164ac8dcca5ff2da00c6a5b3d|7b284caea17f904e5d7acae0830cdea7c910c4664fa0ecc9bd80a79884925223"
    "pool/main/b/brotli/libbrotli1_1.0.9-2+b6|563b4caec1aa5e876bd3355b36e7a38e1484baf5a293b48d1e8bd22db786e4d7|3137de7f71952e710ee9f0df05026b3c6f463be9369a502d57c7696732f1ed22"
    "pool/main/l/lz4/liblz4-1_1.9.4-1|64cde86cef1deaf828bd60297839b59710b5cd8dc50efd4f12643caaee9389d3|f061216ce11aabba8f032dfd6c75c181e782fef7493033b9621a8c3b2953b87e"
    "pool/main/p/protobuf/libprotobuf32_3.21.12-3+deb12u1|e9e4e8cf0d2c48e2e3c17308e2093b3856f470b77e0022b7d906fb1b3551f213|1b0ee5895cda518b5ca1b9c38f33c5d303869f861c42a749f94d4c177d867954"
    "pool/main/libu/libusb-1.0/libusb-1.0-0_1.0.26-1|0a8a6c4a7d944538f2820cbde2a313f2fe6f94c21ffece9e6f372fc2ab8072e1|e0648086b231c9204514d31480d517cb1b51e301ac39e69335a67d01ec785608"
    "pool/main/libz/libzstd/libzstd1_1.5.4+dfsg2-5|6315b5ac38b724a710fb96bf1042019398cb656718b1522279a5185ed39318fa|95e173c9538f96ede4fc275ec7863f395a97dd0ea62454be9bc914efa1b9be93"
)

download_verify() {
    local url="$1" sha="$2" dest="$3"
    if [ -f "${dest}" ] && [ "$(sha256sum "${dest}" | awk '{print $1}')" = "${sha}" ]; then
        return 0
    fi
    mkdir -p "$(dirname "${dest}")"
    curl -fsSL --retry 3 --connect-timeout 15 -o "${dest}.tmp" "${url}" || {
        rm -f "${dest}.tmp"
        return 1
    }
    local got
    got="$(sha256sum "${dest}.tmp" | awk '{print $1}')"
    if [ "${got}" != "${sha}" ]; then
        echo "校验失败：${url} (got ${got}, want ${sha})" >&2
        rm -f "${dest}.tmp"
        return 1
    fi
    mv "${dest}.tmp" "${dest}"
}

build_arch() {
    local arch="$1"
    local work="${CACHE}/work-${arch}"
    local libdir="${OUT}/${arch}/lib"
    local bindir="${OUT}/${arch}"
    rm -rf "${work}" "${OUT}/${arch}"
    mkdir -p "${work}" "${libdir}" "${bindir}"

    local idx=0 spec rel sha amd_sha arm_sha url deb
    for spec in "${PACKAGES[@]}"; do
        idx=$((idx + 1))
        IFS='|' read -r rel amd_sha arm_sha <<< "${spec}"
        if [ "${arch}" = amd64 ]; then
            sha="${amd_sha}"
        else
            sha="${arm_sha}"
        fi
        url="${BASE_URL}/${rel}_${arch}.deb"
        deb="${CACHE}/debs/$(basename "${rel}_${arch}.deb")"
        download_verify "${url}" "${sha}" "${deb}"
        mkdir -p "${work}/${idx}"
        dpkg-deb -x "${deb}" "${work}/${idx}"
    done

    local adb
    adb="$(find "${work}" -path '*/usr/lib/android-sdk/platform-tools/adb' -type f | head -n 1)"
    if [ -z "${adb}" ]; then
        echo "未从 deb 中找到 adb (${arch})" >&2
        return 1
    fi
    install -m 0755 "${adb}" "${bindir}/adb"

    while IFS= read -r -d '' lib; do
        cp -a "${lib}" "${libdir}/"
    done < <(find "${work}" -path '*/usr/lib/*' \( -type f -o -type l \) -name '*.so*' -print0)

    echo "== adb ${arch} =="
    file "${bindir}/adb" | sed 's/^/  /'
    echo "  bundled libs: $(find "${libdir}" -maxdepth 1 -name '*.so*' | wc -l)"
}

build_arch amd64
build_arch arm64
echo "adb 已准备到 ${OUT}"
