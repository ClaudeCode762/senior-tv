# Senior-TV

Fernsehen über Internet (und optional SAT>IP) für Senioren auf Raspberry Pi Zero (2) W, PC oder VM:
einschalten → das Programm läuft. Umschalten mit einer einfachen USB-Fernbedienung, einem FLIRC-Adapter oder einem Gamecontroller.
Alle Einstellungen nehmen Angehörige einmalig über ein Webinterface vor.

Plan und Hintergründe: [PLAN.md](PLAN.md)

## Fertiges Raspberry-Pi-Image (empfohlen)

1. Image laden (GitHub-Release oder Actions-Artefakt):

   | Image | Für |
   |---|---|
   | `seniortv-pi.img.xz` (32 Bit, Artefakt **seniortv-raspberrypi**) | **Pi Zero W**, Pi 1 – läuft auch auf allen anderen |
   | `seniortv-pi64.img.xz` (64 Bit, Artefakt **seniortv-raspberrypi-64bit**) | **Pi Zero 2 W, Pi 3, Pi 4, Pi 5** – empfohlen, schneller |

2. Mit dem **Raspberry Pi Imager** auf eine microSD-Karte schreiben: „Eigenes Image“ wählen.
   - Optional im Imager unter „Einstellungen anpassen“ gleich das **WLAN** eintragen, dann entfällt das Einrichtungs-WLAN. Dort kann man auch SSH und einen Benutzer für die Fernwartung anlegen.
3. Karte in den Pi stecken, HDMI und Fernbedienung anschließen, Strom an. Der erste Start dauert 1–2 Minuten, die Karte wird dabei vergrößert. Dann erscheint der QR-Code.
   - Ohne Kabel und ohne im Imager eingetragenes WLAN öffnet sich sofort das WLAN **SeniorTV-Einrichtung** (ohne Passwort); der Fernseher zeigt zwei QR-Codes dafür.
   - Jederzeit von Hand: **OK-Taste 5 Sekunden gedrückt halten** öffnet (bzw. schließt) das Einrichtungs-WLAN.

**Fernseher zeigt „Kein Signal“?**
- Beim Start erscheint kurz ein Farbverlauf (Regenbogen). Fehlt er: Karte neu beschreiben, Netzteil (≥ 1,2 A) und Mini-HDMI-Adapter prüfen.
- Der HDMI-Ausgang ist fest auf 720p eingestellt (`video=HDMI-A-1:1280x720@60D` in `cmdline.txt`), auch wenn der Fernseher beim Start aus ist.
- Kann der Bildausgabe-Weg (`vo=gpu`) nicht starten, weicht Senior-TV automatisch auf `vo=drm` aus.

Basis: Raspberry Pi OS Lite (Trixie), 32 bzw. 64 Bit. Am Pi 4/5 das Kabel in den HDMI-Anschluss **0** (neben USB-C) stecken.
Pi 5 hat keinen H.264-Hardware-Decoder; er dekodiert per CPU, das reicht problemlos.
Selbst bauen: `make pi` bzw. `sudo PI_ARCH=arm64 ./image/build-pi.sh` (Linux, root, `qemu-user-static`).

## Fire TV Stick (App)

Für alle Fire-TV-Sticks mit Fire OS 5–8 (1. Generation bis 4K Max). Nicht für Geräte mit Vega OS.

1. Am Stick: Einstellungen → Mein Fire TV → Entwickleroptionen → „Apps unbekannter Herkunft“ (bzw. für „Downloader“) erlauben.
   Fehlen die Entwickleroptionen: unter „Info“ 7× auf den Gerätenamen klicken.
2. App **Downloader** installieren, darin die Adresse der Datei `seniortv-firetv.apk` aus dem neuesten Release eingeben, installieren.
3. Senior-TV öffnen: QR-Code scannen, Einrichtung im Handy-Browser (Port 8080).
4. **Home-Taste:** Einstellungen → Bedienungshilfen → „Senior-TV Home-Taste“ einschalten. Dann führt Home immer zurück zu Senior-TV, und die App startet auch unter Fire OS 8 nach dem Einschalten. Fire-TV-Einstellungen bleiben über Home lange drücken erreichbar.

- Fernbedienung: ▲▼ Sender, ◀▶ Lautstärke, OK Sendername, Zurück letzter Sender, Ziffern (falls vorhanden). Lautstärke/Ein-Aus regelt Fire TV selbst.
- Startet nach dem Einschalten automatisch (bei Fire OS 8 nur mit eingeschalteter „Senior-TV Home-Taste“).
- Updates: Webinterface → Wartung → Update installieren, am Fernseher mit OK bestätigen.
- WLAN, Bluetooth und HDMI-CEC regelt Fire OS; die entsprechenden Punkte im Webinterface haben dort keine Wirkung.
- Für Updates über den Knopf muss jede APK mit demselben Schlüssel signiert sein: Secret `ANDROID_KEYSTORE_B64` im Repository (Passwort `seniortv`).

## Installation auf Debian / Raspberry Pi OS

Voraussetzung: frisches **Raspberry Pi OS Lite** (Bookworm/Trixie) oder **Debian 12/13** ohne Desktop, mit Internet.

```bash
sudo apt-get install -y git
```

```bash
git clone https://github.com/ClaudeCode762/senior-tv.git
```

```bash
cd senior-tv && sudo ./install.sh
```

```bash
sudo reboot
```

- `install.sh` installiert mpv, NetworkManager und avahi, legt den Dienst `seniortv` an und schaltet Login und Bootmeldungen auf dem Bildschirm ab.
- Das Programm wird aus `dist/` genommen (`make dist`) oder automatisch gebaut. Fehlt Go, lädt das Skript es nur für den Bau herunter.
- Optionen: `--platform pi|pc|vm`, `--hostname NAME`, `--keep-hostname`, `--no-console-quiet`, `--uninstall` (siehe `./install.sh --help`).

## Erster Start

1. Der Fernseher zeigt einen **QR-Code**. Mit dem Handy scannen, schon öffnet sich die Einrichtung.
   Ohne Netzwerk öffnet das Gerät nach kurzer Zeit das WLAN **„SeniorTV-Einrichtung“**. Der Fernseher zeigt dann zwei QR-Codes: einen zum Verbinden mit dem WLAN, einen für die Einrichtungsseite.
2. Im Assistenten WLAN und Bundesland wählen, fertig.
3. Später erreichbar unter `http://seniortv.local` oder unter der IP-Adresse des Geräts. Ein Passwort gibt es nicht, das Webinterface ist nur im Heimnetz erreichbar.

## Testen in VirtualBox

Image bauen (Linux, root, ca. 5 Minuten):

```bash
sudo apt-get install -y mmdebstrap dosfstools mtools fdisk grub-efi-amd64-bin qemu-utils golang
```

```bash
make vm
```

Ergebnis: `build/seniortv-vm.vdi`. Alternativ das Artefakt **seniortv-virtualbox** aus GitHub Actions laden (`.vdi.xz`, entpacken mit `xz -d`).

VM anlegen (oder mit diesen Werten in der Oberfläche):

```bash
VBoxManage createvm --name SeniorTV --ostype Debian_64 --register
```

```bash
VBoxManage modifyvm SeniorTV --firmware efi --memory 1024 --cpus 2 --graphicscontroller vmsvga --vram 32 --audio-driver default --audio-controller hda --audio-out on --nic1 bridged --bridgeadapter1 "$(VBoxManage list bridgedifs | awk -F': +' '/^Name:/{print $2; exit}')" --usb on --usbxhci on
```

```bash
VBoxManage storagectl SeniorTV --name SATA --add sata --portcount 1
```

```bash
VBoxManage storageattach SeniorTV --storagectl SATA --port 0 --type hdd --medium build/seniortv-vm.vdi
```

```bash
VBoxManage startvm SeniorTV
```

- **EFI muss eingeschaltet sein** (System → „EFI aktivieren“).
- **Netzwerk „Netzwerkbrücke“**, damit Webinterface, `seniortv.local` und SAT>IP-Suche im Heimnetz funktionieren.
- **Bedienung in der VM:** Pfeil hoch/runter oder Bild hoch/runter schaltet um, Ziffern wählen direkt, Enter blendet Info ein, Rücktaste springt zum letzten Sender, Pfeil links/rechts regelt die Lautstärke.
  FLIRC oder Gamepad per USB-Durchreichung (Geräte → USB) testen.
- Test-Login auf der Konsole bzw. per SSH: `admin` / `seniortv`. **Nur für die Test-VM.**
- In der VM wird in Software dekodiert. Auf dem Pi übernimmt der Hardware-Decoder.

## Fernbedienung

| Taste | Aktion |
|---|---|
| ▲ / CH+ / Steuerkreuz ▲ | nächster Sender |
| ▼ / CH− / Steuerkreuz ▼ | vorheriger Sender |
| 0–9 | Direktwahl |
| OK / Enter / Info / Gamepad A | Sendername + Uhrzeit |
| Zurück / Gamepad B | letzter Sender |
| ◀ ▶ / Vol± | Lautstärke |

| OK 5 Sekunden halten | Einrichtungs-WLAN öffnen/schließen |
| Ein/Aus (Power) | Fernseher per HDMI-CEC aus/an (ohne CEC: Wiedergabe anhalten). Fährt den Pi **nie** herunter. |

Andere Tasten lassen sich im Webinterface unter „Fernbedienung → Anlernen“ zuweisen.

**Bluetooth-Fernbedienung, -Tastatur oder -Controller:** Webinterface → „Fernbedienung → Bluetooth-Gerät suchen“, Gerät in den Kopplungsmodus bringen, „Koppeln“. Gekoppelte Geräte verbinden sich nach dem Einschalten selbst wieder. Pi Zero W / Zero 2 W haben Bluetooth eingebaut, sonst ein USB-Bluetooth-Stick.

**Fernbedienung des Fernsehers (HDMI-CEC, Raspberry Pi):** Ist CEC am Fernseher eingeschaltet (Anynet+, SimpLink, Bravia Sync, EasyLink …), schalten Pfeiltasten, Programm +/− und Ziffern der TV-Fernbedienung um.
Wird der Fernseher ausgeschaltet, hält Senior-TV den Stream an. Beim Einschalten läuft er weiter.
Die Optionen stehen im Webinterface unter „Fernbedienung → Fernseher (HDMI-CEC)“. Getestet ist das bisher nur ohne echte Hardware.

## Updates

Webinterface → **Wartung → Software-Update → Nach Updates suchen / Update installieren**.
Lädt das neueste [GitHub-Release](https://github.com/ClaudeCode762/senior-tv/releases) (Programm passend zu Pi/PC), prüft die SHA256-Prüfsumme, installiert und startet neu.
Läuft die neue Version nicht, wird automatisch die vorige wiederhergestellt. Quelle änderbar in `/etc/seniortv/update.conf`.
Neues Release: auf GitHub unter „Releases → Draft a new release“ einen Tag wie `0.2.0` anlegen und veröffentlichen – CI hängt Programme, Prüfsummen und Images an. Für ein schon vorhandenes Release: „Actions → build → Run workflow“ mit dem Tag.

## Protokolle

Unten im Webinterface: **Senior-TV**, **System**, **Vorheriger Start** (z. B. nach einem unerwarteten Ausschalten), **Kernel**, **Herunterladen**.
Direkt: `http://seniortv.local/api/logs?w=system&n=2000`. Das Protokoll bleibt über Neustarts erhalten (max. 64 MB).

## Entwicklung

```bash
make test
```

```bash
make dist
```

- `controller/`: Go-Programm (Senderwahl, mpv-Steuerung über IPC, evdev-Eingabe, Einblendungen, Webinterface, SAT>IP, WLAN über nmcli)
- `channels/channels.json`: Senderliste. Geräte laden sie nachts von `main` nach.
- `image/build-vm.sh`: VirtualBox-Image. `install.sh`: Installation auf Debian/Raspberry Pi OS.
