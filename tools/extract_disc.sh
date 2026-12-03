#!/usr/bin/env bash
# Extract the US PS2 executable and network support files for private research.
set -euo pipefail
cd "$(dirname "$0")/.."
iso=${1:?Usage: tools/extract_disc.sh '/path/to/NBA 2K12 (USA).iso'}

mkdir -p disc/nba2k12 work/nba2k12
7z x -y -odisc/nba2k12 "$iso" \
  SLUS_219.50 SYSTEM.CNF \
  DATA/DNAS280.IMG DATA/NET/EZNETCNF.IRX DATA/NET/EZNETCTL.IRX \
  DATA/NET/INET.IRX DATA/NET/INETCTL.IRX DATA/NET/LIBNET.IRX \
  DATA/NET/MSIFRPC.IRX DATA/NET/NETCNF.IRX DATA/NET/PPP.IRX \
  DATA/NET/PPPOE.IRX DATA/NET/SMAP.IRX

sha256sum "$iso" disc/nba2k12/SLUS_219.50 \
  > work/nba2k12/provenance.sha256
readelf -h -l -S disc/nba2k12/SLUS_219.50 \
  > work/nba2k12/elf.txt
python3 tools/elf_strings.py disc/nba2k12/SLUS_219.50 \
  > work/nba2k12/strings.tsv
