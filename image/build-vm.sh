#!/bin/bash
# Baut ein VirtualBox-Testimage (Debian 13 amd64 + Senior-TV) als .vdi.
# Ablauf: mmdebstrap → install.sh im chroot → ext4/EFI-Partitionen ohne Loop-Mounts → VDI.
#
#   sudo ./image/build-vm.sh [Ausgabeverzeichnis]
#
# Benötigt: mmdebstrap, e2fsprogs, dosfstools, mtools, fdisk, grub-efi-amd64-bin, qemu-utils
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/build}"
SUITE="${SUITE:-trixie}"
MIRROR="${MIRROR:-http://deb.debian.org/debian}"
DISK_MB="${DISK_MB:-4096}"
ESP_MB=64
WORK="$OUT/work"

[ "$(id -u)" = 0 ] || { echo "bitte als root ausführen" >&2; exit 1; }
for t in mmdebstrap mke2fs mkfs.vfat mcopy sfdisk grub-mkstandalone qemu-img; do
	command -v "$t" >/dev/null || { echo "fehlt: $t" >&2; exit 1; }
done

BIN="$ROOT/dist/seniortv-linux-amd64"
[ -x "$BIN" ] || make -C "$ROOT" dist

rm -rf "$WORK"
mkdir -p "$WORK/rootfs" "$OUT"

# Proxy aus der Umgebung an apt durchreichen (z. B. in CI)
APTOPT=()
[ -n "${http_proxy:-}" ] && APTOPT+=(--aptopt="Acquire::http::Proxy \"$http_proxy\"")

echo "==> Grundsystem ($SUITE)"
mmdebstrap --variant=minbase --components=main,non-free-firmware \
	--include=systemd-sysv,udev,dbus,kmod,linux-image-amd64,initramfs-tools,iproute2,iputils-ping,sudo,openssh-server,less,nano,locales,tzdata,firmware-linux-free,git \
	"${APTOPT[@]}" \
	--customize-hook='mkdir -p "$1/opt/senior-tv"' \
	--customize-hook="cp -a '$ROOT/install.sh' '$ROOT/channels' '$ROOT/controller' '$ROOT/dist' \"\$1/opt/senior-tv/\"" \
	--customize-hook='chroot "$1" /opt/senior-tv/install.sh --platform vm --no-start --binary /opt/senior-tv/dist/seniortv-linux-amd64' \
	--customize-hook='echo "Europe/Berlin" > "$1/etc/timezone"; ln -sf /usr/share/zoneinfo/Europe/Berlin "$1/etc/localtime"' \
	--customize-hook='sed -i "s/^# *de_DE.UTF-8/de_DE.UTF-8/" "$1/etc/locale.gen"; chroot "$1" locale-gen; echo LANG=de_DE.UTF-8 > "$1/etc/default/locale"' \
	--customize-hook='chroot "$1" useradd -m -s /bin/bash -G sudo admin; echo "admin:seniortv" | chroot "$1" chpasswd' \
	--customize-hook='printf "LABEL=seniortv-root / ext4 defaults,noatime,commit=60 0 1\n" > "$1/etc/fstab"' \
	--customize-hook='rm -rf "$1"/var/cache/apt/archives/*.deb "$1"/var/lib/apt/lists/*' \
	"$SUITE" "$WORK/rootfs" "$MIRROR"

echo "==> Bootloader (GRUB, EFI)"
cat >"$WORK/grub.cfg" <<'EOF'
set timeout=0
search --no-floppy --label seniortv-root --set=root
linux /vmlinuz root=LABEL=seniortv-root ro quiet loglevel=3 vt.global_cursor_default=0 consoleblank=0 console=tty3
initrd /initrd.img
boot
EOF
grub-mkstandalone -O x86_64-efi -o "$WORK/BOOTX64.EFI" \
	--modules="part_gpt ext2 search search_label linux normal gzio all_video efi_gop" \
	"boot/grub/grub.cfg=$WORK/grub.cfg"

echo "==> Dateisysteme"
ROOT_MB=$((DISK_MB - ESP_MB - 2))
mkfs.vfat -n ESP -C "$WORK/esp.img" $((ESP_MB * 1024)) >/dev/null
mmd -i "$WORK/esp.img" ::/EFI ::/EFI/BOOT
mcopy -i "$WORK/esp.img" "$WORK/BOOTX64.EFI" ::/EFI/BOOT/BOOTX64.EFI
mke2fs -q -t ext4 -L seniortv-root -d "$WORK/rootfs" "$WORK/root.img" "${ROOT_MB}M"

echo "==> Festplatte"
RAW="$WORK/disk.raw"
truncate -s "${DISK_MB}M" "$RAW"
sfdisk -q "$RAW" <<EOF
label: gpt
start=1MiB, size=${ESP_MB}MiB, type=C12A7328-F81F-11D2-BA4B-00A0C93EC93B, name=ESP
start=$((1 + ESP_MB))MiB, size=${ROOT_MB}MiB, type=0FC63DAF-8483-4772-8E79-3D69D8477DE4, name=root
EOF
dd if="$WORK/esp.img" of="$RAW" bs=1M seek=1 conv=notrunc status=none
dd if="$WORK/root.img" of="$RAW" bs=1M seek=$((1 + ESP_MB)) conv=notrunc status=none

qemu-img convert -O vdi "$RAW" "$OUT/seniortv-vm.vdi"
if [ "${KEEP_RAW:-0}" = 1 ]; then
	mv "$RAW" "$OUT/seniortv-vm.raw"
fi
rm -rf "$WORK"
echo "==> Fertig: $OUT/seniortv-vm.vdi"
