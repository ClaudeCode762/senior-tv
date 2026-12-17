#!/bin/bash
# Senior-TV installer: macht aus einer frischen Debian- oder Raspberry-Pi-OS-Installation
# (Lite, ohne Desktop) ein Senior-TV-Gerät.
#
#   sudo ./install.sh                 # installieren / aktualisieren
#   sudo ./install.sh --uninstall     # entfernen (Pakete bleiben)
#
# Optionen:
#   --binary PATH      fertiges seniortv-Programm verwenden (sonst: dist/ oder aus Quellcode bauen)
#   --platform P       pi | pc | vm   (Standard: automatisch)
#   --hostname NAME    Gerätename im Netz (Standard: seniortv → http://seniortv.local)
#   --keep-hostname    Hostname nicht ändern
#   --no-start         Dienst nicht sofort starten (z. B. beim Image-Bau im chroot)
#   --no-console-quiet Boot-Meldungen/Login auf dem Bildschirm nicht abschalten
set -euo pipefail

SRC="$(cd "$(dirname "$0")" && pwd)"
BINARY=""
PLATFORM=""
HOSTNAME_NEW="seniortv"
KEEP_HOSTNAME=0
START=1
QUIET=1
UNINSTALL=0
GO_VERSION="1.24.7"

while [ $# -gt 0 ]; do
	case "$1" in
	--binary) BINARY="$2"; shift ;;
	--platform) PLATFORM="$2"; shift ;;
	--hostname) HOSTNAME_NEW="$2"; shift ;;
	--keep-hostname) KEEP_HOSTNAME=1 ;;
	--no-start) START=0 ;;
	--no-console-quiet) QUIET=0 ;;
	--uninstall) UNINSTALL=1 ;;
	-h | --help) sed -n '2,16p' "$0"; exit 0 ;;
	*) echo "Unbekannte Option: $1" >&2; exit 1 ;;
	esac
	shift
done

log() { printf '\033[1m==> %s\033[0m\n' "$*"; }
die() { printf 'Fehler: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || die "bitte mit sudo ausführen"
command -v apt-get >/dev/null || die "nur für Debian/Raspberry Pi OS"

in_chroot() { [ "$(stat -c %d:%i /)" != "$(stat -c %d:%i /proc/1/root/. 2>/dev/null || echo x)" ]; }

if [ "$UNINSTALL" = 1 ]; then
	log "Entferne Senior-TV"
	systemctl disable --now seniortv.service 2>/dev/null || true
	rm -f /etc/systemd/system/seniortv.service /etc/systemd/system/seniortv-update.service /usr/local/bin/seniortv /usr/local/bin/seniortv.prev /usr/local/sbin/seniortv-update
	rm -rf /usr/share/seniortv /etc/seniortv
	rm -f /etc/polkit-1/rules.d/50-seniortv.rules /etc/NetworkManager/dnsmasq-shared.d/seniortv.conf
	rm -f /etc/systemd/system.conf.d/seniortv-watchdog.conf
	systemctl disable seniortv-wifi.service 2>/dev/null || true
	rm -f /etc/systemd/system/seniortv-wifi.service
	nmcli con delete SeniorTV-Einrichtung 2>/dev/null || true
	systemctl enable getty@tty1.service 2>/dev/null || true
	systemctl daemon-reload
	echo "Einstellungen liegen noch in /var/lib/seniortv (bei Bedarf löschen)."
	exit 0
fi

ARCH="$(dpkg --print-architecture)"
case "$ARCH" in
amd64) GOARCH=amd64; GOARM="" ;;
arm64) GOARCH=arm64; GOARM="" ;;
armhf | armel) GOARCH=arm; GOARM=6 ;; # ARMv6 läuft auf allen Raspberry Pis
*) die "Architektur $ARCH wird nicht unterstützt" ;;
esac

if [ -z "$PLATFORM" ]; then
	if grep -qi raspberry /proc/device-tree/model 2>/dev/null || [ -f /boot/firmware/config.txt ]; then
		PLATFORM=pi
	elif systemd-detect-virt -q 2>/dev/null; then
		PLATFORM=vm
	else
		PLATFORM=pc
	fi
fi
log "Plattform: $PLATFORM ($ARCH)"

# ---------------------------------------------------------------- Pakete
log "Installiere Pakete"
export DEBIAN_FRONTEND=noninteractive
apt-get update -q
PKGS="mpv v4l-utils iw rfkill bluez network-manager dnsmasq-base avahi-daemon libnss-mdns fonts-dejavu-core ca-certificates curl alsa-utils dbus"
apt-cache show polkitd >/dev/null 2>&1 && PKGS="$PKGS polkitd" || PKGS="$PKGS policykit-1"
# shellcheck disable=SC2086
apt-get install -y -q --no-install-recommends $PKGS

# ---------------------------------------------------------------- Programm
if [ -z "$BINARY" ] && [ -x "$SRC/dist/seniortv-linux-$GOARCH${GOARM:+v$GOARM}" ]; then
	BINARY="$SRC/dist/seniortv-linux-$GOARCH${GOARM:+v$GOARM}"
fi
if [ -z "$BINARY" ]; then
	log "Baue seniortv aus dem Quellcode"
	GO=""
	if command -v go >/dev/null && go version | grep -Eq 'go1\.(2[1-9]|[3-9][0-9])'; then
		GO=go
	else
		TMPGO="$(mktemp -d)"
		trap 'rm -rf "$TMPGO"' EXIT
		case "$GOARCH" in arm) GOTAR=armv6l ;; *) GOTAR=$GOARCH ;; esac
		log "Lade Go $GO_VERSION herunter (nur für den Bau, wird danach gelöscht)"
		curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-${GOTAR}.tar.gz" | tar -xz -C "$TMPGO"
		GO="$TMPGO/go/bin/go"
	fi
	VERSION="$(git -C "$SRC" describe --always --dirty 2>/dev/null || echo local)"
	(cd "$SRC/controller" && CGO_ENABLED=0 GOOS=linux GOARCH=$GOARCH GOARM=$GOARM GOCACHE="${TMPGO:-/tmp}/gocache" \
		"$GO" build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$SRC/controller/seniortv.bin" .)
	BINARY="$SRC/controller/seniortv.bin"
fi
install -m 0755 "$BINARY" /usr/local/bin/seniortv
install -d /usr/share/seniortv /etc/seniortv
install -m 0644 "$SRC/channels/channels.json" /usr/share/seniortv/channels.json

# ---------------------------------------------------------------- Benutzer
log "Lege Benutzer seniortv an"
id seniortv >/dev/null 2>&1 || useradd --system --home-dir /var/lib/seniortv --shell /usr/sbin/nologin seniortv
for g in video render input audio netdev bluetooth systemd-journal; do
	getent group "$g" >/dev/null && usermod -aG "$g" seniortv
done
install -d -o seniortv -g seniortv -m 0755 /var/lib/seniortv

# ---------------------------------------------------------------- mpv-Profil je Plattform
log "Schreibe Wiedergabe-Einstellungen"
case "$PLATFORM" in
pi)
	cat >/etc/seniortv/mpv.conf <<'EOF'
# Raspberry Pi: Hardware-Decoder (V4L2 M2M), Ausgabe direkt per DRM/KMS.
# Bildschirm auf 720p stellen: weniger Rechenaufwand, der Fernseher skaliert hoch.
vo=gpu
gpu-context=drm
hwdec=v4l2m2m-copy
drm-mode=1280x720
ao=alsa
video-sync=audio
# Falls das Bild ruckelt oder schwarz bleibt, ausprobieren:
# vo=drm
# hwdec=no
EOF
	;;
vm)
	cat >/etc/seniortv/mpv.conf <<'EOF'
# Virtuelle Maschine (VirtualBox/QEMU): Software-Dekodierung, Ausgabe per DRM ohne 3D.
vo=drm
hwdec=no
ao=alsa
EOF
	;;
*)
	cat >/etc/seniortv/mpv.conf <<'EOF'
# PC/Mini-PC: automatische Hardware-Dekodierung, Ausgabe per DRM/KMS.
vo=gpu
gpu-context=drm
hwdec=auto-safe
ao=alsa
EOF
	;;
esac

# ---------------------------------------------------------------- Updates
# Root-Helfer: lädt das neueste GitHub-Release, prüft SHA256, installiert,
# startet neu und kehrt zur alten Version zurück, falls die neue nicht läuft.
# Wird vom Webinterface über seniortv-update.service gestartet.
install -d /etc/seniortv
[ -f /etc/seniortv/update.conf ] || cat >/etc/seniortv/update.conf <<'EOF'
# GitHub-Repository für Updates (Releases)
REPO=ClaudeCode762/senior-tv
EOF
cat >/usr/local/sbin/seniortv-update <<'EOF'
#!/bin/sh
# Senior-TV Update aus GitHub-Releases
set -u
REPO=ClaudeCode762/senior-tv
API=https://api.github.com
[ -f "${UPDATE_CONF:-/etc/seniortv/update.conf}" ] && . "${UPDATE_CONF:-/etc/seniortv/update.conf}"
STATUS=${STATUS:-/var/lib/seniortv/update.json}
BIN=${BIN:-/usr/local/bin/seniortv}
TMP=$(mktemp -d /var/tmp/seniortv-update.XXXXXX)
trap 'rm -rf "$TMP"' EXIT

status() { # state message [version]
	printf '{"state":"%s","message":"%s","version":"%s","time":"%s"}\n' \
		"$1" "$(printf '%s' "$2" | tr -d '"\\')" "${3:-}" "$(date -Iseconds)" >"$STATUS.tmp"
	chown seniortv: "$STATUS.tmp" 2>/dev/null
	mv "$STATUS.tmp" "$STATUS"
}
fail() { status error "$1"; echo "Update fehlgeschlagen: $1" >&2; exit 1; }

case "$(uname -m)" in
	x86_64) ARCH=amd64 ;;
	aarch64|arm64) ARCH=arm64 ;;
	armv6l|armv7l|armhf|arm*) ARCH=armv6 ;;
	*) fail "Unbekannte Plattform $(uname -m)" ;;
esac
ASSET=seniortv-linux-$ARCH

status running "Suche neueste Version …"
curl -fsSL -m 30 -H 'Accept: application/vnd.github+json' \
	"$API/repos/$REPO/releases/latest" -o "$TMP/rel.json" ||
	fail "GitHub nicht erreichbar oder noch kein Release vorhanden"
TAG=$(grep -o '"tag_name": *"[^"]*"' "$TMP/rel.json" | head -1 | sed 's/.*"\([^"]*\)"$/\1/')
url_of() { grep -o '"browser_download_url": *"[^"]*/'"$1"'"' "$TMP/rel.json" | head -1 | sed 's/.*"\(http[^"]*\)"$/\1/'; }
BURL=$(url_of "$ASSET"); SURL=$(url_of SHA256SUMS)
[ -n "$TAG" ] && [ -n "$BURL" ] || fail "Release $TAG enthält kein $ASSET"
[ -n "$SURL" ] || fail "Release $TAG enthält keine Prüfsummen (SHA256SUMS)"

status running "Lade $TAG …" "$TAG"
curl -fsSL -m 600 "$BURL" -o "$TMP/$ASSET" || fail "Download fehlgeschlagen"
curl -fsSL -m 60 "$SURL" -o "$TMP/SHA256SUMS" || fail "Prüfsummen-Download fehlgeschlagen"
(cd "$TMP" && grep " $ASSET\$" SHA256SUMS | sha256sum -c - >/dev/null 2>&1) || fail "Prüfsumme stimmt nicht – Update verworfen"
chmod 0755 "$TMP/$ASSET"
NEWV=$("$TMP/$ASSET" -version 2>/dev/null) || fail "Neue Version startet nicht auf diesem Gerät"

status running "Installiere $NEWV …" "$NEWV"
cp -p "$BIN" "$BIN.prev" 2>/dev/null || true
install -m 0755 "$TMP/$ASSET" "$BIN.new" && mv "$BIN.new" "$BIN" || fail "Installation fehlgeschlagen"
systemctl restart seniortv.service
sleep 25
if systemctl is-active --quiet seniortv.service; then
	status done "Version $NEWV installiert" "$NEWV"
	exit 0
fi
# Rückfall auf die vorige Version
[ -f "$BIN.prev" ] && mv "$BIN.prev" "$BIN"
systemctl restart seniortv.service
fail "Neue Version $NEWV lief nicht – alte Version wiederhergestellt"
EOF
chmod 0755 /usr/local/sbin/seniortv-update
cat >/etc/systemd/system/seniortv-update.service <<'EOF'
[Unit]
Description=Senior-TV: Update aus GitHub-Releases installieren
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/seniortv-update
TimeoutStartSec=15min
EOF

# ---------------------------------------------------------------- Dienst
cat >/etc/systemd/system/seniortv.service <<'EOF'
[Unit]
Description=Senior-TV
After=systemd-user-sessions.service network.target sound.target
Wants=network.target

[Service]
User=seniortv
Group=seniortv
SupplementaryGroups=video render input audio bluetooth systemd-journal
# NET_BIND_SERVICE: Webinterface auf Port 80; NET_ADMIN: HDMI-CEC-Monitor (cec-ctl --monitor)
AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_ADMIN
RuntimeDirectory=seniortv
ExecStart=/usr/local/bin/seniortv
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

# Hardware-Watchdog: hängt das System, startet es neu (Pi: bcm2835_wdt)
install -d /etc/systemd/system.conf.d
cat >/etc/systemd/system.conf.d/seniortv-watchdog.conf <<'EOF'
[Manager]
RuntimeWatchdogSec=15
RebootWatchdogSec=2min
EOF

# ---------------------------------------------------------------- Rechte für WLAN/Neustart
install -d /etc/polkit-1/rules.d
cat >/etc/polkit-1/rules.d/50-seniortv.rules <<'EOF'
// Senior-TV darf WLAN einrichten und das Gerät neu starten.
polkit.addRule(function(action, subject) {
    if (subject.user == "seniortv" &&
        (action.id.indexOf("org.freedesktop.NetworkManager.") == 0 ||
         (action.id == "org.freedesktop.systemd1.manage-units" &&
          action.lookup("unit") == "seniortv-update.service" &&
          action.lookup("verb") == "start") ||
         action.id == "org.freedesktop.login1.reboot" ||
         action.id == "org.freedesktop.login1.reboot-multiple-sessions")) {
        return polkit.Result.YES;
    }
});
EOF

# ---------------------------------------------------------------- Netzwerk
log "Richte Netzwerk ein (NetworkManager, Einrichtungs-WLAN, seniortv.local)"
# Ethernet ohne eigene Konfiguration übernimmt NetworkManager
if [ -f /etc/NetworkManager/NetworkManager.conf ] && ! grep -q '^\[ifupdown\]' /etc/NetworkManager/NetworkManager.conf; then
	printf '\n[ifupdown]\nmanaged=false\n' >>/etc/NetworkManager/NetworkManager.conf
fi
# Captive Portal: im Einrichtungs-WLAN zeigen alle Namen auf das Gerät
install -d /etc/NetworkManager/dnsmasq-shared.d
echo 'address=/#/10.42.0.1' >/etc/NetworkManager/dnsmasq-shared.d/seniortv.conf
# offenes Einrichtungs-WLAN (nur aktiv, solange kein Netz vorhanden ist)
CON=/etc/NetworkManager/system-connections/SeniorTV-Einrichtung.nmconnection
cat >"$CON" <<'EOF'
[connection]
id=SeniorTV-Einrichtung
type=wifi
autoconnect=false

[wifi]
mode=ap
ssid=SeniorTV-Einrichtung
band=bg

[ipv4]
method=shared
address1=10.42.0.1/24

[ipv6]
method=disabled
EOF
chmod 600 "$CON"
# WLAN-Land setzen und WLAN entsperren (Raspberry Pi OS sperrt WLAN, bis ein Land gesetzt ist)
if [ "$PLATFORM" = pi ]; then
	if command -v raspi-config >/dev/null && ! in_chroot; then
		raspi-config nonint do_wifi_country DE || true
	fi
	cat >/etc/systemd/system/seniortv-wifi.service <<'EOF2'
[Unit]
Description=Senior-TV: WLAN und Bluetooth entsperren (Land DE)
After=systemd-rfkill.service NetworkManager.service
Wants=NetworkManager.service

[Service]
Type=oneshot
ExecStart=-/usr/sbin/rfkill unblock wifi
ExecStart=-/usr/sbin/rfkill unblock bluetooth
ExecStart=-/usr/sbin/iw reg set DE
# Raspberry Pi OS schaltet WLAN in NetworkManager ab, bis ein Land gesetzt ist
ExecStart=-/usr/bin/nmcli radio wifi on

[Install]
WantedBy=multi-user.target
EOF2
	systemctl enable seniortv-wifi.service 2>/dev/null || true
	# WLAN in NetworkManager einschalten (Raspberry Pi OS liefert es ausgeschaltet aus)
	install -d /var/lib/NetworkManager
	if [ -f /var/lib/NetworkManager/NetworkManager.state ]; then
		sed -i 's/^WirelessEnabled=.*/WirelessEnabled=true/' /var/lib/NetworkManager/NetworkManager.state
	else
		printf '[main]\nNetworkingEnabled=true\nWirelessEnabled=true\nWWANEnabled=true\n' >/var/lib/NetworkManager/NetworkManager.state
	fi
	# gespeicherte rfkill-Sperren verwerfen
	rm -f /var/lib/systemd/rfkill/*
	# Ersteinrichtungs-Assistent von Raspberry Pi OS (Benutzer anlegen) würde den Bildschirm blockieren
	systemctl disable userconfig.service 2>/dev/null || true
	systemctl mask userconfig.service 2>/dev/null || true
fi

if [ "$KEEP_HOSTNAME" = 0 ]; then
	echo "$HOSTNAME_NEW" >/etc/hostname
	if grep -q '^127.0.1.1' /etc/hosts; then
		sed -i "s/^127.0.1.1.*/127.0.1.1\t$HOSTNAME_NEW/" /etc/hosts
	else
		printf '127.0.1.1\t%s\n' "$HOSTNAME_NEW" >>/etc/hosts
	fi
	in_chroot || hostnamectl set-hostname "$HOSTNAME_NEW" 2>/dev/null || true
fi

# ---------------------------------------------------------------- Protokolle
# Protokoll über Neustarts behalten (Webinterface: "Vorheriger Start"), klein halten wegen SD-Karte
install -d /etc/systemd/journald.conf.d /var/log/journal
cat >/etc/systemd/journald.conf.d/50-seniortv.conf <<'EOF'
[Journal]
Storage=persistent
SystemMaxUse=64M
SyncIntervalSec=1m
EOF
in_chroot || systemctl restart systemd-journald 2>/dev/null || true

# ---------------------------------------------------------------- Ein/Aus-Taste
# Die Ein/Aus-Taste einer Fernbedienung darf das Gerät nie herunterfahren:
# Senior-TV schaltet damit nur den Fernseher (HDMI-CEC).
install -d /etc/systemd/logind.conf.d
cat >/etc/systemd/logind.conf.d/50-seniortv.conf <<'EOF'
[Login]
HandlePowerKey=ignore
HandlePowerKeyLongPress=ignore
HandleRebootKey=ignore
HandleRebootKeyLongPress=ignore
HandleSuspendKey=ignore
HandleSuspendKeyLongPress=ignore
HandleHibernateKey=ignore
HandleHibernateKeyLongPress=ignore
HandleLidSwitch=ignore
HandleLidSwitchExternalPower=ignore
HandleLidSwitchDocked=ignore
EOF
in_chroot || systemctl try-reload-or-restart systemd-logind.service 2>/dev/null || true

# ---------------------------------------------------------------- Bluetooth
log "Richte Bluetooth für Fernbedienungen ein"
if [ -f /etc/bluetooth/main.conf ]; then
	# Adapter beim Start einschalten, damit gekoppelte Fernbedienungen sich selbst verbinden
	if grep -q '^#\?AutoEnable' /etc/bluetooth/main.conf; then
		sed -i 's/^#\?AutoEnable.*/AutoEnable=true/' /etc/bluetooth/main.conf
	fi
fi
if [ -f /etc/bluetooth/input.conf ]; then
	# manche günstige Fernbedienungen/Controller koppeln sonst nicht
	sed -i 's/^#\?ClassicBondedOnly.*/ClassicBondedOnly=false/' /etc/bluetooth/input.conf
fi
systemctl enable bluetooth.service 2>/dev/null || true
[ "$PLATFORM" = pi ] && systemctl enable hciuart.service 2>/dev/null || true

# ---------------------------------------------------------------- Bildschirm ruhig stellen
if [ "$QUIET" = 1 ]; then
	log "Schalte Login und Boot-Meldungen auf dem Fernseher ab"
	systemctl disable getty@tty1.service 2>/dev/null || true
	systemctl mask getty@tty1.service 2>/dev/null || true
	EXTRA="quiet loglevel=3 vt.global_cursor_default=0 consoleblank=0"
	[ "$PLATFORM" = pi ] && EXTRA="$EXTRA cfg80211.ieee80211_regdom=DE"
	if [ -f /boot/firmware/cmdline.txt ] || [ -f /boot/cmdline.txt ]; then
		CMD=/boot/firmware/cmdline.txt; [ -f "$CMD" ] || CMD=/boot/cmdline.txt
		for opt in $EXTRA; do grep -qw "${opt%%=*}" "$CMD" || sed -i "1s/\$/ $opt/" "$CMD"; done
		sed -i '1s/console=tty1/console=tty3/' "$CMD"
	elif [ -f /etc/default/grub ]; then
		grep -q 'vt.global_cursor_default' /etc/default/grub ||
			sed -i "s/^GRUB_CMDLINE_LINUX_DEFAULT=\"\(.*\)\"/GRUB_CMDLINE_LINUX_DEFAULT=\"\1 $EXTRA\"/" /etc/default/grub
		sed -i 's/^GRUB_TIMEOUT=.*/GRUB_TIMEOUT=0/' /etc/default/grub
		command -v update-grub >/dev/null && ! in_chroot && update-grub || true
	fi
fi

# ---------------------------------------------------------------- Raspberry Pi
if [ "$PLATFORM" = pi ]; then
	CFG=/boot/firmware/config.txt; [ -f "$CFG" ] || CFG=/boot/config.txt
	if [ -f "$CFG" ]; then
		grep -q '^dtoverlay=vc4-kms-v3d' "$CFG" || echo 'dtoverlay=vc4-kms-v3d' >>"$CFG"
		# Regenbogen beim Start sichtbar lassen: zeigt, dass der Pi bootet
		sed -i '/^disable_splash=1$/d' "$CFG"
		grep -q '^hdmi_force_hotplug=' "$CFG" || echo 'hdmi_force_hotplug=1' >>"$CFG"
	fi
	# Mit KMS wirkt hdmi_force_hotplug nicht: HDMI-Ausgang im Kernel erzwingen (720p),
	# sonst bleibt der Fernseher auf "Kein Signal", wenn er beim Start aus war
	# oder das EDID über den Mini-HDMI-Adapter nicht gelesen werden kann.
	CMD=/boot/firmware/cmdline.txt; [ -f "$CMD" ] || CMD=/boot/cmdline.txt
	if [ -f "$CMD" ] && ! grep -q 'video=HDMI-A-1' "$CMD"; then
		sed -i '1s/$/ video=HDMI-A-1:1280x720@60D/' "$CMD"
	fi
fi

systemctl daemon-reload 2>/dev/null || true
systemctl enable seniortv.service NetworkManager.service avahi-daemon.service 2>/dev/null || true
if [ "$START" = 1 ] && ! in_chroot; then
	systemctl restart NetworkManager avahi-daemon 2>/dev/null || true
	systemctl restart seniortv.service
fi

log "Fertig."
echo "Webinterface: http://$HOSTNAME_NEW.local  (oder http://<IP-Adresse>)"
[ "$START" = 1 ] && ! in_chroot && echo "Ein Neustart wird empfohlen: sudo reboot" || true
