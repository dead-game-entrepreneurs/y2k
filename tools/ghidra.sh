#!/usr/bin/env bash
# Keep Ghidra settings, projects, and exports inside the ignored workspace.
set -euo pipefail
cd "$(dirname "$0")/.."

ghidra_install=${GHIDRA_INSTALL_DIR:-$HOME/.local/opt/ghidra_12.1.4_PUBLIC}
export XDG_CONFIG_HOME="$PWD/work/ghidra-config"
export XDG_CACHE_HOME="$PWD/work/ghidra-cache"
export GHIDRA_HEADLESS_JAVA_OPTIONS="${GHIDRA_HEADLESS_JAVA_OPTIONS:-} -Duser.home=$PWD/work/ghidra-home"
mkdir -p ghidra work/nba2k12

headless="$ghidra_install/support/analyzeHeadless"

decompile() {
  if [ "$#" -lt 2 ]; then
    echo 'Usage: tools/ghidra.sh decompile OUTPUT SELECTOR ...' >&2
    exit 2
  fi
  exec "$headless" ghidra nba2k12 \
    -process SLUS_219.50 -noanalysis -readOnly \
    -scriptPath ghidra/scripts -postScript Research.java "$@"
}

case "${1:-}" in
  import)
    shift
    exec "$headless" ghidra nba2k12 \
      -import disc/nba2k12/SLUS_219.50 \
      -processor r5900:LE:32:default \
      -analysisTimeoutPerFile 600 \
      -log work/nba2k12/import.log "$@"
    ;;
  decompile)
    shift
    decompile "$@"
    ;;
  scope)
    shift
    "$headless" ghidra nba2k12 \
      -process SLUS_219.50 -noanalysis -readOnly \
      -scriptPath ghidra/scripts -postScript Research.java \
      work/nba2k12/bootstrap.c \
      'refs:nba2k9.games.2ksports.com' 'refs:Locating Servers.' \
      'code:0x0018e9e8' 'code:0x00193af8' 'code:0x001ecce0' \
      'code:0x001eb458'
    "$headless" ghidra nba2k12 \
      -process SLUS_219.50 -noanalysis -readOnly \
      -scriptPath ghidra/scripts -postScript Research.java \
      work/nba2k12/control.c \
      'code:0x001e9c08' 'code:0x001eb518' 'code:0x001ec420' \
      'code:0x001ea618' 'code:0x001ef858' 'asm:0x001e9a68' \
      'asm:0x001e9908' 'code:0x001e97d0' 'code:0x001f32c0'
    exec "$headless" ghidra nba2k12 \
      -process SLUS_219.50 -noanalysis -readOnly \
      -scriptPath ghidra/scripts -postScript Research.java \
      work/nba2k12/udp.c \
      'code:0x00194f68' 'code:0x001f6e50' 'code:0x001f7210' \
      'code:0x00190170' 'code:0x0050b4a0'
    ;;
  *)
    echo 'Usage: tools/ghidra.sh import | scope | decompile OUTPUT SELECTOR ...' >&2
    exit 2
    ;;
esac
