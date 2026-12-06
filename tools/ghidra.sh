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
  map)
    # Functions reachable from the gameplay world update (0x003a42b8), one
    # root per subsystem in call order. See docs/games/nba2k12/sim-map.md.
    shift
    roots=()
    for a in 0011d030 001c9fa0 00116010 0030bd28 0026a738 001be520 00325338 \
      00202b90 00392250 002529f8 003924c0 0012ebe8 001ac6f8 00487ec8 00491bb8 \
      00492cf8 00304e48 0010ee20 004b59e0 003a2108 004b7ad0 0037b360 00384af8 \
      00386c18 003a05c0 0012e948 00498c38 0049d998 003945e0 00367ab8 00336da0 \
      0039dbf8 001cd9f0 0010b258 001020e0 0037f508 001be570 0011e110; do
      roots+=("s$a=0x$a")
    done
    # Code reached only through pointers: player behaviour descriptors, the
    # script native table and callbacks seen in live call stacks.
    data=docs/games/nba2k12/data
    for f in $(awk -F, 'NR>1{sub(/\r$/,""); print $2; if($3!="")print $3}' "$data/behavior-descriptors.csv" | sort -u); do
      roots+=("behavior=$f")
    done
    for f in $(awk -F, 'NR>1{sub(/\r$/,""); if($3!="")print $3; if($4!="")print $4}' "$data/script-natives.csv" | sort -u); do
      roots+=("native=$f")
    done
    for f in 0x0029f3e0 0x00210860 0x00244974 0x0039d650 0x00397370 0x0011be94; do
      roots+=("callback=$f")
    done
    exec "$headless" ghidra nba2k12 \
      -process SLUS_219.50 -noanalysis -readOnly \
      -scriptPath ghidra/scripts -postScript MapCalls.java \
      "${1:-work/nba2k12/worldmap.tsv}" "${roots[@]}"
    ;;
  callers)
    shift
    if [ "$#" -lt 2 ]; then
      echo 'Usage: tools/ghidra.sh callers OUTPUT 0xADDRESS ...' >&2
      exit 2
    fi
    exec "$headless" ghidra nba2k12 \
      -process SLUS_219.50 -noanalysis -readOnly \
      -scriptPath ghidra/scripts -postScript CallerRoots.java "$@"
    ;;
  *)
    echo 'Usage: tools/ghidra.sh import | scope | map [OUTPUT] | callers OUTPUT ADDRESS ... | decompile OUTPUT SELECTOR ...' >&2
    exit 2
    ;;
esac
