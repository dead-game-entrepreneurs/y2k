#!/usr/bin/env bash
# Build the PS2Float reference driver used by test_ps2float.py.
#
#   tools/ps2float_test/build.sh            # -> tools/ps2float_test/build/ps2float_ref
#   PCSX2_SRC=/path/to/pcsx2 tools/ps2float_test/build.sh
#
# PS2Float.cpp/.h are copied unmodified from the PCSX2 tree into build/ so that
# their quoted includes ("Common.h", "common/BitUtils.h") resolve to the tiny
# stubs in ./stubs instead of the real PCSX2 headers. The source tree is never
# written to. Equivalent manual build:
#   cp $PCSX2_SRC/PS2Float.{cpp,h} build/
#   g++ -std=c++20 -O2 -msse2 -frounding-math -Istubs -Ibuild \
#       build/PS2Float.cpp driver.cpp -o build/ps2float_ref
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
src="${PCSX2_SRC:-/home/logan/pcsx2-mcp/pcsx2-softfloat/pcsx2}"
cxx="${CXX:-g++}"
mkdir -p "$here/build"
cp "$src/PS2Float.cpp" "$src/PS2Float.h" "$here/build/"
"$cxx" -std=c++20 -O2 -msse2 -frounding-math -fno-fast-math -Wall -Wno-unused-function \
    -I"$here/stubs" -I"$here/build" \
    "$here/build/PS2Float.cpp" "$here/driver.cpp" -o "$here/build/ps2float_ref"
echo "built $here/build/ps2float_ref"
