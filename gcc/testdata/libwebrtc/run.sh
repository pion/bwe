#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 The Pion community <https://pion.ly>
# SPDX-License-Identifier: MIT
set -euo pipefail

cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
(
  cd "$work"
  # Shiguredo M160, WebRTC af168e84bf68c2224eb4646cb142d0552276cf8e.
  curl -fsSL --retry 5 -o webrtc.tgz \
    https://github.com/shiguredo-webrtc-build/webrtc-build/releases/download/m160.8195.0.1/webrtc.ubuntu-24.04_x86_64.tar.gz
  echo "1bd0b6bdcdb30c87c3312313f200ecc7c8497947c7d0831dd38a7d3186dc738d  webrtc.tgz" | sha256sum -c -
  tar xzf webrtc.tgz

  # Match Chromium's libc++ ABI using the revisions in the verified archive.
  libcxx=$(sed -n 's/^WEBRTC_SRC_THIRD_PARTY_LIBCXX_SRC_COMMIT=//p' webrtc/VERSIONS)
  tools=$(sed -n 's/^WEBRTC_SRC_BUILDTOOLS_COMMIT=//p' webrtc/VERSIONS)
  host=https://chromium.googlesource.com
  # Use the exact estimator revision the Go port targets. M160 supplies
  # the surrounding WebRTC APIs, but has different loss model defaults.
  revision=cf3ef74a9a8ad40b9d10eeed239588d0f1940bb7
  path=modules/congestion_controller/goog_cc
  mkdir -p "pinned/$path" cxx
  for file in loss_based_bwe_v2.{cc,h}; do
    curl -fsSL --retry 5 "https://webrtc.googlesource.com/src/+/$revision/$path/$file?format=TEXT" \
      | base64 -d > "pinned/$path/$file"
  done
  (cd "pinned/$path" && sha256sum -c <<'SUMS'
9fa217442d96e519e78b2dec3cfae50a263adf8c17d3c28c24a0d808c939898b  loss_based_bwe_v2.cc
0782bdfd95723da2411e037745d39f03906925b13363c222cb32d6428729ea08  loss_based_bwe_v2.h
SUMS
  )

  curl -fsSL --retry 5 "$host/external/github.com/llvm/llvm-project/libcxx.git/+archive/$libcxx/include.tar.gz" \
    -o headers.tgz
  tar xzf headers.tgz -C cxx
  for header in __config_site __assertion_handler; do
    curl -fsSL --retry 5 "$host/chromium/src/buildtools/+/$tools/third_party/libc++/$header?format=TEXT" \
      | base64 -d > "cxx/$header"
  done
)

include="$work/webrtc/include"
"${CXX:-clang++-21}" -O2 -DNDEBUG -std=c++20 -fno-exceptions -fno-rtti \
  -DWEBRTC_POSIX -DWEBRTC_LINUX -D_LIBCPP_HARDENING_MODE=_LIBCPP_HARDENING_MODE_NONE \
  -I"$work/pinned" -nostdinc++ -isystem "$work/cxx" -isystem "$include" -isystem "$include/third_party/abseil-cpp" \
  "$work/pinned/modules/congestion_controller/goog_cc/loss_based_bwe_v2.cc" \
  testdata/libwebrtc/reference.cc "$work/webrtc/lib/libwebrtc.a" -pthread -o "$work/bwe-reference"

# Two warm-up reports, then complete loss forces the minimum bitrate.
"$work/bwe-reference" > "$work/actual" <<'INPUT'
2 2000000 100000 0
0 1000 1
250 1000 1
1 2000000 100000 0
500 1000 1
1 2000000 100000 0
750 1000 1
INPUT
diff -u - "$work/actual" <<'EXPECTED'
2000000 3 0
2000000 3 0
100000 2 1
EXPECTED

if [[ ! -f loss_based_bwe_v2.go ]]; then
  echo "Native smoke test passed. Skipping Go comparison until pion/bwe#85 lands."
  exit 0
fi
PATH="$work:$PATH" go test -count=1 -tags libwebrtc -run '^TestLibWebRTC$' -v .
