#!/bin/bash
# Baut ein fertiges Raspberry-Pi-Image: offizielles Raspberry Pi OS Lite + Senior-TV
# (install.sh im chroot).
#   PI_ARCH=armhf (Standard): 32 Bit – alle Modelle inkl. Pi Zero W / Pi 1
#   PI_ARCH=arm64:            64 Bit – Pi Zero 2 W, 3, 4, 5 (schneller auf Pi 4/5)
#
#   sudo [PI_ARCH=arm64] ./image/build-pi.sh [Ausgabeverzeichnis]
#
# Benötigt: curl, xz, parted, e2fsprogs, qemu-user-static (binfmt für ARM aktiv)
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/build}"
PI_ARCH="${PI_ARCH:-armhf}"
case "$PI_ARCH" in
	armhf) GOBIN=armv6; QEMU=qemu-arm; NAME=seniortv-pi ;;
	arm64) GOBIN=arm64; QEMU=qemu-aarch64; NAME=seniortv-pi64 ;;
	*) echo "PI_ARCH muss armhf oder arm64 sein" >&2; exit 1 ;;
esac
URL="${PIOS_URL:-https://downloads.raspberrypi.com/raspios_lite_${PI_ARCH}_latest}"
EXTRA_MB="${EXTRA_MB:-1024}"
WORK="$OUT/$NAME-work"
MNT="$WORK/mnt"
IMG="$WORK/$NAME.img"

[ "$(id -u)" = 0 ] || { echo "bitte als root ausführen" >&2; exit 1; }
for t in curl xz parted losetup e2fsck resize2fs sfdisk mcopy; do
	command -v "$t" >/dev/null || { echo "fehlt: $t" >&2; exit 1; }
done
grep -qs '^enabled' "/proc/sys/fs/binfmt_misc/$QEMU" || { echo "ARM-Emulation ($QEMU, qemu-user-static/binfmt) ist nicht aktiv" >&2; exit 1; }

BIN="$ROOT/dist/seniortv-linux-$GOBIN"
[ -x "$BIN" ] || make -C "$ROOT" dist

LOOPS=()
cleanup() {
	set +e
	for m in dev/pts dev proc sys run ""; do
		mountpoint -q "$MNT/$m" && umount -l "$MNT/$m"
	done
	for l in "${LOOPS[@]}"; do losetup -d "$l"; done
}
trap cleanup EXIT

mkdir -p "$OUT/cache" "$MNT"
echo "==> Raspberry Pi OS Lite laden"
REAL="$(curl -fsSIL -o /dev/null -w '%{url_effective}' "$URL")"
CACHE="$OUT/cache/$(basename "$REAL")"
[ -s "$CACHE" ] || curl -fL --retry 3 -o "$CACHE" "$REAL"
echo "    $(basename "$REAL")"
xz -dc "$CACHE" >"$IMG"

echo "==> Image um ${EXTRA_MB} MB vergrößern"
truncate -s +"${EXTRA_MB}M" "$IMG"
parted -s "$IMG" resizepart 2 100%

# Partitionen über Offsets einbinden (funktioniert auch ohne udev/Partitions-Geräte).
# Die Boot-Partition (FAT) wird nicht eingehängt, sondern mit mtools bearbeitet.
part() { sfdisk -J "$IMG" | python3 -c "import json,sys;p=json.load(sys.stdin)['partitiontable']['partitions'][$1];print(p['start']*512, p['size']*512)"; }
read -r BOFF BSIZE < <(part 0)
read -r ROFF RSIZE < <(part 1)
ROOT_LOOP="$(losetup -f --show -o "$ROFF" --sizelimit "$RSIZE" "$IMG")"; LOOPS+=("$ROOT_LOOP")
e2fsck -fy "$ROOT_LOOP" >/dev/null || true
resize2fs "$ROOT_LOOP" >/dev/null

mount "$ROOT_LOOP" "$MNT"
mkdir -p "$MNT/boot/firmware"
BOOTIMG="$IMG@@$BOFF"
export MTOOLS_SKIP_CHECK=1
for f in cmdline.txt config.txt; do mcopy -o -i "$BOOTIMG" "::/$f" "$MNT/boot/firmware/$f"; done
mount -t proc proc "$MNT/proc"
mount -t sysfs sys "$MNT/sys"
mount --bind /dev "$MNT/dev"
mount --bind /dev/pts "$MNT/dev/pts"
mount -t tmpfs tmpfs "$MNT/run"
cp -L /etc/resolv.conf "$MNT/etc/resolv.conf.seniortv"
mv "$MNT/etc/resolv.conf" "$MNT/etc/resolv.conf.orig" 2>/dev/null || true
cp "$MNT/etc/resolv.conf.seniortv" "$MNT/etc/resolv.conf"

echo "==> Senior-TV installieren (chroot, ARM-Emulation – dauert einige Minuten)"
mkdir -p "$MNT/opt/senior-tv/dist"
cp -a "$ROOT/install.sh" "$ROOT/channels" "$ROOT/controller" "$MNT/opt/senior-tv/"
cp "$BIN" "$MNT/opt/senior-tv/dist/"
# Dienste dürfen im chroot nicht starten
printf '#!/bin/sh\nexit 101\n' >"$MNT/usr/sbin/policy-rc.d"
chmod +x "$MNT/usr/sbin/policy-rc.d"
chroot "$MNT" /opt/senior-tv/install.sh --platform pi --no-start --binary /opt/senior-tv/dist/seniortv-linux-$GOBIN
rm -f "$MNT/usr/sbin/policy-rc.d"
chroot "$MNT" apt-get clean
# geänderte Boot-Dateien zurück auf die FAT-Partition
for f in cmdline.txt config.txt; do mcopy -o -i "$BOOTIMG" "$MNT/boot/firmware/$f" "::/$f"; rm -f "$MNT/boot/firmware/$f"; done
rm -rf "$MNT/opt/senior-tv/dist" "$MNT/opt/senior-tv/controller/vendor"

rm -f "$MNT/etc/resolv.conf" "$MNT/etc/resolv.conf.seniortv"
mv "$MNT/etc/resolv.conf.orig" "$MNT/etc/resolv.conf" 2>/dev/null || true
VERSION="$(git -C "$ROOT" describe --always --dirty 2>/dev/null || echo dev)"
echo "Senior-TV $VERSION, gebaut $(date -u +%F) aus $(basename "$REAL")" >"$MNT/etc/seniortv-release"

cleanup
trap - EXIT

echo "==> Komprimieren"
xz -T0 -6 -f "$IMG"
mv "$IMG.xz" "$OUT/$NAME.img.xz"
rm -rf "$WORK"
echo "==> Fertig: $OUT/$NAME.img.xz"
