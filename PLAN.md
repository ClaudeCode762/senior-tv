# Senior-TV – Plan

Ziel: Raspberry Pi Zero (2) W am Fernseher, der nach dem Einschalten sofort ein Programm zeigt. Quellen: Internet-Streams der Öffentlich-rechtlichen und optional ein SAT>IP-Receiver (dann auch Privatsender in SD). Einrichtung und Einstellungen einmalig über ein Webinterface, danach Bedienung nur mit einfacher USB-Fernbedienung, FLIRC-USB-Adapter (beliebige IR-Fernbedienung) oder USB-Gamecontroller: Programm hoch/runter, Zifferntasten, mehr nicht. Kein Menü, kein Desktop, keine Updates-Dialoge.

---

## 1. Rahmenbedingungen Hardware

| Punkt | Pi Zero W | Konsequenz |
|---|---|---|
| CPU | 1× ARMv6 @ 1 GHz, 512 MB RAM | kein Browser, kein Kodi, keine Desktop-UI |
| Video-HW-Decoder | H.264 bis 1080p (über V4L2-M2M) | nur H.264-Streams, **auf 720p begrenzen** (TLS + HLS-Demux kosten CPU) |
| WLAN | 2,4 GHz, 802.11n | ca. 3–5 Mbit/s je Stream nötig, reicht |
| USB | 1× Micro-USB OTG | USB-Fernbedienung/FLIRC/Gamepad über OTG-Adapter (ggf. Mini-Hub) |
| HDMI-CEC | ja (`/dev/cec0` mit `vc4-kms-v3d`) | TV an/aus-Erkennung + TV-Fernbedienung (optional, im Webinterface abschaltbar) |
| Architektur | ARMv6 | **kein Widevine-DRM möglich** (siehe waipu) |
| MPEG-2-Decoder | HW nur mit Lizenzschlüssel (Pi 0–3), sonst Software | SD-Privatsender per SAT>IP: Zero W grenzwertig, **Zero 2 W problemlos** |

Empfehlung: Software für Zero W bauen, aber **Pi Zero 2 W** (gleiche Bauform, gleicher Preis-Bereich, ARMv7/64-bit, 4 Kerne) als Zielhardware bevorzugen → deutlich mehr Reserve, gleiche Images (armhf) laufen dort ebenfalls. Mit SAT>IP (MPEG-2-SD + Deinterlacing, 8–15 Mbit/s HD-Transportstrom über WLAN) wird der Zero 2 W praktisch Pflicht.

---

## 2. Senderquellen

### 2.1 Öffentlich-rechtliche (Phase 1)
- Sender: Das Erste, ZDF, 3sat, arte, phoenix, tagesschau24, ONE, ZDFneo, ZDFinfo, KiKA, ARD alpha, BR, HR, MDR, NDR, rbb, SR, SWR, WDR, (optional DW).
- Quelle der URLs: die offiziellen HLS-Livestreams der Sender (ARD-/ZDF-CDNs, die auch die Mediatheken nutzen). Gepflegte Sammlung: [jnk22/kodinerds-iptv](https://github.com/jnk22/kodinerds-iptv) (`iptv/kodi/kodi.m3u`), laut [heise](https://www.heise.de/tipps-tricks/Kodi-IPTV-einrichten-4676549.html) frei empfangbare Sender.
- Rechtlich:
  - Streams sind frei und ohne Anmeldung für Deutschland abrufbar (finanziert über Rundfunkbeitrag). Privates Anschauen über einen eigenen Player ist unproblematisch und gängige Praxis.
  - Es gibt **keine ausdrückliche Lizenz** für die Drittnutzung der URLs. Deshalb: nur direkter Abruf vom Original-CDN, **kein Re-Streaming, kein Proxy, kein Hosting**, keine Logos in hoher Qualität mitliefern (eigene schlichte Sendernamen/-nummern).
  - Manche Inhalte (Sport, Spielfilme) sind geo-geblockt → Gerät muss in DE stehen; ggf. Ersatzbild statt Schwarzbild.
- URLs ändern sich gelegentlich → `channels.json` versioniert im Repo, Gerät holt sich täglich die aktuelle Liste (signiert, s. 6.), mit Fallback-URL pro Sender.

### 2.2 waipu.tv (RTL, ProSieben, …) – Ergebnis der Prüfung
- **Keine offizielle/öffentliche API.** Das Kodi-Addon [pvr.waipu](https://kodi.wiki/view/Add-on:Waipu.tv_PVR_Client) ist inoffiziell (nicht von Exaring AG) und nutzt eine nachgebaute Schnittstelle.
- Private Sender bei waipu sind **Widevine-DRM**-geschützt; das Addon braucht `inputstream.adaptive` + `inputstreamhelper`, der das Widevine-CDM aus ChromeOS-Images lädt ([Kodi-Forum](https://forum.kodi.tv/showthread.php?tid=332491)). Dieses CDM gibt es nur für ARMv7/ARM64, **nicht für ARMv6 (Zero W)**.
- Zusätzlich: Nutzung einer inoffiziellen Schnittstelle verstößt sehr wahrscheinlich gegen die waipu-AGB; Sperre des Kontos möglich.
- **Entscheidung: waipu nicht anbinden.** RTL/ProSieben & Co. kommen stattdessen über SAT>IP (2.3), falls ein Receiver vorhanden ist; sonst weglassen.
- Optionen für später:
  - a) Pi Zero 2 W + Kodi + pvr.waipu: technisch machbar, aber Kodi-UI ist zu komplex, AGB-Risiko, kein Teil dieses Projekts.
  - b) Wer Privatsender braucht: offizielles waipu-Gerät (z. B. Fire-TV-Stick mit waipu-App) zusätzlich; Senior-TV schaltet per CEC nicht dazwischen.
- Gleiches gilt für Joyn, Zattoo, RTL+: alle DRM-geschützt.

### 2.3 SAT>IP-Receiver (optional, bevorzugte Quelle wenn vorhanden)
Ein SAT>IP-Server im Heimnetz setzt Satellitenempfang (Astra 19,2° Ost) in Netzwerkstreams um. Vorteile gegenüber Internet-Streams:
- **Privatsender legal und ohne Abo**: RTL, Sat.1, ProSieben, VOX, kabel eins, RTLZWEI, n-tv, Welt, … sind auf Astra **in SD unverschlüsselt** (derzeit, vor Umsetzung prüfen). HD-Privatsender (HD+) sind verschlüsselt → nicht nutzbar.
- **Öffentlich-rechtliche in HD** (ARD/ZDF/Dritte: H.264 720p50, progressiv) → HW-Decoder, kein Deinterlacing.
- Kein Geo-Blocking, keine wechselnden URLs, unabhängig von der Internetleitung, kurze Verzögerung.
- Untertitel: Videotext-Untertitel (Seite 150/777) und DVB-Untertitel im Transportstrom → mpv/ffmpeg (libzvbi).

Technik:
- **Erkennung**: SSDP/UPnP (`urn:ses-com:device:SatIPServer:1`) → Receiver wird im Webinterface automatisch gefunden, Tuneranzahl aus der Gerätebeschreibung.
- **Abruf**: RTSP (`rtsp://<ip>/?src=1&freq=…&pol=…&msys=dvbs2&sr=…&pids=…`). Der Controller macht RTSP SETUP/PLAY selbst (inkl. Keep-Alive) und reicht den MPEG-TS an mpv weiter → unabhängig von ffmpeg-SAT>IP-Eigenheiten. Falls der Receiver HTTP-Streaming anbietet (z. B. minisatip, Digital Devices), wird HTTP bevorzugt.
- **Senderliste**: mitgelieferte Astra-Transponder-/PID-Tabelle in `channels.json` (Sender-ID wie bei IP-Streams) + optional Sendersuchlauf/M3U-Import vom Receiver.
- **Bandbreite**: SD ~3–5 Mbit/s, HD ~8–15 Mbit/s über WLAN → Signalqualität im Setup testen; nur benötigte PIDs anfordern.

**Quellenwahl pro Sender** (automatisch, im Webinterface änderbar):
1. SAT>IP, wenn Receiver erreichbar und Tuner frei,
2. sonst Internet-Stream (nur Öffentlich-rechtliche),
3. sonst „Kein Empfang“-Bildschirm. Privatsender ohne erreichbaren Receiver werden übersprungen.

Benötigte Info: **Modell des SAT>IP-Receivers** (Tuneranzahl, HTTP-Unterstützung, M3U-Export).

---

## 3. Architektur

```
┌────────────── Raspberry Pi OS Lite (armhf), read-only root ──────────────┐
│                                                                          │
│  seniortv-controller (Go, statisches Binary, GOARM=6)                    │
│   ├─ Kanalliste laden (channels.json)                                    │
│   ├─ Master-Playlist auflösen → Variante ≤720p / ≤4 Mbit wählen          │
│   ├─ SAT>IP: SSDP-Erkennung, RTSP-Session, TS → mpv; Quellen-Fallback    │
│   ├─ Eingaben: evdev (USB-FB, FLIRC, Gamepad); CEC nur TV an/aus        │
│   ├─ steuert mpv über JSON-IPC-Socket                                    │
│   ├─ Watchdog: Stream hängt → Neustart, Fallback-URL                     │
│   ├─ OSD-Texte (Sendername, "Kein Empfang", Uhrzeit, Setup-QR-Code)      │
│   └─ Webinterface (eingebettet, net/http, Port 80, seniortv.local)       │
│                                                                          │
│  mpv  --vo=gpu --gpu-context=drm --hwdec=v4l2m2m-copy (kein X/Wayland)   │
│                                                                          │
│  systemd: seniortv.service, Hardware-Watchdog, NetworkManager, avahi     │
│  /data (rw-Partition): config.json, config.last-good.json, state.json    │
└──────────────────────────────────────────────────────────────────────────┘
```

Komponenten:
- **OS-Basis**: Raspberry Pi OS Lite 32-bit (unterstützt Zero W weiterhin), gebaut mit `pi-gen` + eigener Stage → reproduzierbares `.img`.
- **Player**: `mpv` direkt auf DRM/KMS, Hardware-Decoding V4L2-M2M. Fallback-Profil `--hwdec=no` + 540p falls HW-Decode zickt (früh auf echter Hardware testen!).
- **Controller**: Go (ARMv6-tauglich, ~10 MB RAM, startet schnell). Alternative Python verworfen: langsamer Start, mehr RAM.
- **Webinterface im Controller**: kein separater Webserver; statisches HTML/CSS/JS per `go:embed`, JSON-API. Änderungen wirken sofort (Controller lädt Config live).
- **Variantenwahl im Controller**: Master-`.m3u8` selbst parsen und direkt die passende Variante an mpv geben → unabhängig von mpv-Optionen, CPU-Last planbar.

---

## 4. Bedienkonzept (Senioren)

### 4.1 Eingabegeräte (alle über Linux `evdev`, keine Treiber nötig)
| Gerät | Meldet sich als | Hinweise |
|---|---|---|
| Einfache USB-Fernbedienung (2,4-GHz-Funk-Dongle, z. B. Seniorenmodelle mit großen Tasten) | HID-Tastatur/Consumer-Control (`KEY_UP`, `KEY_CHANNELUP`, `KEY_1` …) | Funk → keine Sichtlinie nötig; Modelle **ohne** Maus-/Airmouse-Funktion wählen |
| FLIRC USB | HID-Tastatur | einmalig am PC mit FLIRC-Software auf beliebige IR-Fernbedienung (z. B. alte TV-FB oder Senioren-Universal-FB) anlernen; Mapping liegt im Stick → Pi sieht nur Tasten |
| USB-Gamecontroller | Joystick/Gamepad (`BTN_SOUTH`, `ABS_HAT0X/Y` …) | Steuerkreuz = Sender, A = Info, B = Zurück; keine Ziffern → nur Hoch/Runter-Bedienung |

- Controller öffnet **alle** passenden `/dev/input/event*` (Hotplug via udev/inotify), Gerät jederzeit tauschbar.
- Keymap in `keymap.toml` (Linux-Keycode → Aktion), Standardprofile für Tastatur-HID und Gamepad mitgeliefert.
- Fremde Eingaben (z. B. Maus-Bewegung einer Airmouse) werden ignoriert.
- Dauerdruck (Key-Repeat) beim Senderwechsel gedrosselt: max. 1 Wechsel/400 ms, damit niemand versehentlich durch 20 Sender rauscht.

### 4.2 Tastenbelegung
| Aktion | Fernbedienung / FLIRC | Gamepad |
|---|---|---|
| nächster/vorheriger Sender | CH+/CH−, ▲/▼ | Steuerkreuz ▲/▼ |
| Direktwahl | 0–9 (nach 1,5 s Pause) | – |
| Sendername + Uhrzeit groß (5 s) | OK / Info | A |
| letzter Sender | Zurück | B |
| Lautstärke | am TV (Pi-Pegel fest) oder VOL+/− falls vorhanden | Steuerkreuz ◀/▶ (optional) |
| alles andere | ignoriert | ignoriert |

### 4.3 Verhalten
- Pi startet → **zuletzt gesehener Sender** (Standard: Das Erste). Kein Startbildschirm.
- Optional CEC: TV aus → Stream stoppen (spart Datenvolumen), TV an → sofort weiter. Ohne CEC läuft der Stream einfach durch.
- Senderwechsel: Vollbild-Einblendung „3 – ZDF“ in großer Schrift, hoher Kontrast, schwarzer Hintergrund bis Bild da ist.
- Fehler: nie technische Meldungen. Nur „Kein Empfang – bitte kurz warten“ und automatische Wiederholung; nach 3 Fehlversuchen nächste Fallback-URL.
- Senderreihenfolge fest wie gewohnt: 1 Das Erste, 2 ZDF, 3 Regional (einstellbar), dann Rest.

---

## 5. Webinterface – „einmal einrichten, nie mehr anfassen“

Alles, was Angehörige einstellen, geht übers Handy/PC im Browser. Am Gerät selbst gibt es keine Einstellungen; die Fernbedienung bleibt reine Senderwahl.

### 5.1 Ersteinrichtung (Setup-Assistent)
1. Pi startet ohne bekanntes WLAN → öffnet Hotspot **„SeniorTV-Einrichtung“** (NetworkManager-AP) mit Captive Portal.
2. TV zeigt groß: QR-Code „mit WLAN verbinden“ + kurze Anleitung. Handy scannt → Einrichtungsseite öffnet sich automatisch.
3. Assistent, 4 Schritte, je eine Seite:
   1. **WLAN** wählen (Scan-Liste) + Passwort → Verbindung wird getestet, bevor der Hotspot schließt.
   2. **Wohnort/Bundesland** → Regionalsender auf Platz 3, Senderliste vorsortiert.
   3. **Fernbedienung anlernen** (optional): „Drücken Sie jetzt die Taste für *nächster Sender*“ … → Keymap gespeichert. Standardprofile greifen ohne Anlernen.
   4. Fertig – kein Passwort (Entscheidung: nur die Familie nutzt das Webinterface im Heimnetz).
4. Gerät wechselt ins Heim-WLAN, TV zeigt „Fertig“ + Adresse `http://seniortv.local` und spielt Sender 1.
- Alternative für Technik-Affine: `seniortv.txt` auf der Boot-Partition (gleiche Felder) → überspringt den Assistenten.

### 5.2 Einstellungen im Betrieb (`http://seniortv.local`, ohne Login)
| Bereich | Einstellungen |
|---|---|
| **Sender** | Reihenfolge per Drag & Drop, Sender aus-/einblenden, Startsender („zuletzt gesehen“ oder fest), Senderliste jetzt aktualisieren |
| **Untertitel & Ton** | Untertitel an/aus (global + je Sender; bei SAT>IP Videotext-/DVB-Untertitel), Untertitelgröße, Audiodeskription/Originalton bevorzugen – jeweils *sofern im Stream vorhanden* (wird pro Sender angezeigt) |
| **Anzeige** | Größe der Einblendungen (Sendername, Uhrzeit), Uhrzeit dauerhaft in der Ecke an/aus, Einblenddauer |
| **Ton** | Grundlautstärke des Pi (damit TV-Lautstärke wie gewohnt passt), Lautstärkeanpassung je Sender (ausgleichen lauter/leiser Sender) |
| **Fernbedienung** | erkannte Geräte anzeigen, Tasten neu anlernen, Direktwahl an/aus, Umschalt-Sperre (ms) |
| **Fernseher (CEC)** | TV aus → Stream stoppen an/aus; Schlafmodus nach X Stunden ohne Tastendruck („Schauen Sie noch?“) |
| **SAT>IP** | Receiver automatisch finden/manuell eintragen, Tuner-Status, Sendersuchlauf/M3U-Import, Quelle je Sender (SAT/Internet/Auto), Empfangsqualität |
| **Netzwerk** | WLAN wechseln, Signalstärke, Bandbreitentest, Qualitätsstufe (Auto/540p/720p) |
| **Wartung** | Fernwartung (Tailscale) an/aus, Neustart, Einstellungen sichern/wiederherstellen (JSON-Download), Werkseinstellungen |
| **Status** | aktueller Sender, Stream-Qualität, Fehlerprotokoll der letzten 7 Tage (verständlich formuliert), Version |

- Vorschau-Prinzip: Änderung wird sofort live am TV übernommen; „Rückgängig“ für 30 s.
- Oberfläche: schlichtes HTML + wenig Vanilla-JS (keine Build-Kette, < 100 KB), mobil zuerst, große Bedienelemente, deutsch.

### 5.3 Sicherheit
- Webinterface nur im lokalen Netz, kein Cloud-Dienst, keine Portfreigabe.
- **Kein Passwort** (Entscheidung): nur die Familie im Heimnetz greift zu.
- **Kein Zurücksetzen per Tastenkombination** (Entscheidung: zu riskant). Werkseinstellungen nur im Webinterface mit Bestätigung.

### 5.4 Selbstheilung („nie mehr anfassen“)
- **Config**: atomar schreiben, Schema-Version + Migration; ungültige Config → automatisch `config.last-good.json`.
- **Senderliste**: täglich nachts signiert aktualisieren; Nutzer-Reihenfolge/ausgeblendete Sender bleiben erhalten (Zuordnung über stabile Sender-ID, nicht URL). Neue Sender landen ausgeblendet am Ende.
- **WLAN weg**: TV zeigt „Keine Internetverbindung – Router prüfen“; nach 10 min ohne bekanntes WLAN zusätzlich Einrichtungs-Hotspot parallel.
- **Read-only Root** (overlayfs) → robust gegen Stromausfall/Stecker ziehen. Nur `/data` beschreibbar.
- Hardware-Watchdog (`bcm2835_wdt`) + systemd-Restart; nächtlicher Neustart optional.
- **Updates**: Senderliste automatisch. OS/Controller-Updates später als A/B-Image mit automatischem Rollback; bis dahin manuell.
- **Fernwartung** (optional, Standard aus): Tailscale (ARMv6-Builds vorhanden) → Webinterface und SSH für Angehörige von unterwegs.

---

## 6. Repo-Struktur & Stand der Umsetzung

```
senior-tv/
├─ controller/          Go-Programm: Senderwahl, mpv-IPC, evdev-Eingabe, Einblendungen,
│  │                    QR-Einrichtungsbildschirm, Webinterface, SAT>IP (SSDP + M3U-Import), WLAN (nmcli)
│  └─ web/              Webinterface (HTML/CSS/JS, per go:embed eingebettet)
├─ channels/channels.json  Senderliste (28 öffentlich-rechtliche Sender); Geräte laden nachts von main nach
├─ install.sh           macht aus Debian / Raspberry Pi OS ein Senior-TV (auch --uninstall)
├─ image/build-vm.sh    VirtualBox-Testimage (Debian 13 amd64, EFI) als .vdi
├─ image/build-pi.sh    fertiges Raspberry-Pi-Image (Raspberry Pi OS Lite armhf + Senior-TV)
└─ .github/workflows/   Tests, Programme für amd64/arm64/armv6, VM-Image, Kanal-Check
```

Umgesetzt und in einer VM (QEMU, EFI) getestet: Boot in ca. 30 s direkt ins Programm, QR-Code beim ersten Start, Einrichtungsassistent, Senderwechsel per Tastatur (▲▼, Ziffern, Zurück, Info), Einblendungen, Fallback „Kein Empfang“ mit automatischem Neuversuch, Webinterface-API.

Noch offen bzw. nicht auf echter Hardware getestet:
- Raspberry Pi (Hardware-Decoder, Leistung Zero W) → Meilenstein 1
- HDMI-CEC (über `cec-ctl`): umgesetzt, aber ohne Hardware nicht getestet – TV-Fernbedienung schaltet um (Tasten anlernbar), TV aus → Wiedergabe stoppt, TV an → läuft weiter
- SAT>IP: eigener RTSP/RTP-Client + mitgelieferte Astra-19,2°-Liste (Daten: satindex.de), getestet mit simuliertem Receiver – nicht mit echtem Gerät (z. B. EyeTV Netstream 4Sat)
- Einrichtungs-WLAN/Captive Portal (in der VM kein WLAN)
- Read-only-Root mit eigener Datenpartition, A/B-Updates
- Signatur der Senderliste (derzeit HTTPS von GitHub)

## 7. Meilensteine

1. **Machbarkeit auf echter Hardware** (Zero W): mpv + HW-Decode + 720p-HLS von Das Erste/ZDF, CPU-Last und Umschaltzeit messen; zusätzlich SAT>IP-Stream (HD H.264 + SD MPEG-2) per mpv. *Entscheidet über Zero W vs. Zero 2 W.*
2. **Controller MVP**: Kanalliste, mpv-IPC, Tastatur-Eingabe, OSD, letzter Sender.
3. **Eingabegeräte**: evdev-Hotplug, Keymaps für USB-FB, FLIRC und Gamepad; Test mit je einem Gerät. Optional CEC nur für TV an/aus.
4. **Image-Build**: pi-gen-Stage, read-only, Watchdog, Autostart → flashbares Image.
5. **Webinterface**: JSON-API + Einstellungsseiten (Sender, Untertitel, Anzeige, Ton), Live-Übernahme.
6. **SAT>IP**: SSDP-Erkennung, RTSP-Client, Transponder-Tabelle, Quellen-Fallback, Videotext-Untertitel; MPEG-2-SD-Last auf Zero W/Zero 2 W messen.
7. **Setup-Assistent**: Hotspot + Captive Portal + QR-Code am TV, WLAN-Test, Fernbedienung anlernen.
8. **Kanallisten-Pflege**: CI-Check, signierte Auto-Updates.
9. **Praxistest** mit 1–2 Senioren über 2 Wochen, Bedienung nachjustieren.

---

## 8. Risiken

| Risiko | Gegenmaßnahme |
|---|---|
| Zero W zu schwach für HLS über TLS | Meilenstein 1 zuerst; sonst Zero 2 W |
| Stream-URLs ändern sich | CI-Check + Fallback-URLs + Auto-Update |
| USB-FB sendet unerwartete Keycodes | konfigurierbare Keymap, Lernmodus beim Einrichten |
| Nur ein USB-Port am Zero | OTG-Adapter; FLIRC/Dongle direkt, kein Hub nötig |
| Geo-Blocking einzelner Sendungen | Ersatzbild „Sendung online nicht verfügbar“ statt Fehler |
| MPEG-2-SD (Privatsender) zu schwer für Zero W | Zero 2 W; ggf. MPEG-2-Lizenzschlüssel (Pi 0–3) falls noch erhältlich |
| HD-Transportstrom über 2,4-GHz-WLAN zu groß | nur nötige PIDs, Empfang im Setup testen; sonst USB-LAN-Adapter |
| SAT>IP-Tuner belegt (anderer Nutzer) | automatisch auf Internet-Stream ausweichen |
| Privatsender schalten SD-Ausstrahlung ab | dann entfallen sie wieder; ÖR bleiben über SAT/Internet |
| Rechtliche Unschärfe der URLs | nur Direktabruf vom Sender-CDN, kein Weiterverteilen |
| Untertitel nicht in jedem Live-Stream | pro Sender im Webinterface anzeigen, ob verfügbar |
| Captive Portal auf manchen Handys zickig | Fallback-Adresse `http://10.42.0.1` am TV einblenden |
| `seniortv.local` (mDNS) im Heimnetz nicht auflösbar | IP-Adresse zusätzlich am TV (Info-Taste lang) und im Router sichtbar |
| waipu/Privatsender | bewusst ausgeschlossen (DRM + AGB) |

### Nachtrag: Bluetooth, Einrichtungs-WLAN, HDMI
- Bluetooth-Fernbedienungen: `bluetooth.go` (bluetoothctl: suchen, koppeln mit Agent NoInputNoOutput, vertrauen, verbinden, entfernen), Webinterface „Fernbedienung → Bluetooth“. Gekoppelte HID-Geräte laufen über den normalen evdev-Eingang.
- Einrichtungs-WLAN: Raspberry Pi OS liefert WLAN in NetworkManager abgeschaltet aus (`WirelessEnabled=false`) → Installer schaltet es ein, Controller ruft vor dem Hotspot `nmcli radio wifi on`. Ohne Kabel und ohne gespeichertes WLAN öffnet der Hotspot nach 15 s.
- OK/Info 5 s halten → Einrichtungs-WLAN öffnen/schließen (evdev-Loslass-Ereignisse, CEC „User Control Released“ bzw. Zeitablauf). Manuell geöffnet schließt es nach 15 min, falls ein WLAN gespeichert ist. Zusätzlich Knopf unter „Netzwerk“.
- HDMI: `video=HDMI-A-1:1280x720@60D` erzwingt den Ausgang (KMS ignoriert `hdmi_force_hotplug`). Regenbogen-Splash wieder an als Boot-Anzeige. mpv weicht auf `vo=drm` aus, wenn `vo=gpu` nicht startet.
- Ein/Aus-Taste (KEY_POWER/SLEEP/WAKEUP/POWER2): systemd-logind ignoriert sie (`/etc/systemd/logind.conf.d/50-seniortv.conf`), Senior-TV schaltet damit nur den Fernseher per CEC (Standby / Image View On + Active Source). Config v3 ergänzt die Belegung.
- FRITZ!Box Cable: Erkennung per SSDP (Name/DVBC), Import von `/dvbc/tvhd.m3u` + `tvsd.m3u` (HD zuerst). Neuer Import ersetzt alte Adressen.
- Updates: `seniortv-update.service` (root, oneshot) lädt das neueste GitHub-Release, prüft SHA256SUMS, testet `-version`, installiert, Rückfall bei Fehlstart. Webinterface startet den Dienst per polkit (nur diese Unit, nur „start“).

### Fire-TV-App (android/)
- Kotlin, minSdk 21 (Stick 1. Gen), ExoPlayer/Media3 1.8 (letzte Version mit API 21). libmpv-Android scheidet aus (minSdk 26).
- Go-Controller läuft unverändert als `libseniortv.so` (linux/arm, arm64) im App-Prozess; `-app-player` statt mpv, gleiches JSON-Protokoll; Overlays als strukturierte Daten (`osd`) → native Views, QR per ZXing.
- Tasten: Android-Keycodes „a<code>“ → Controller-Keymap (config v4).
- DNS über `-dns` (LinkProperties), IP für den QR-Code per UDP-Trick, Webinterface auf 8080.
- Updates: Controller prüft Release, App lädt `seniortv-firetv.apk` und öffnet den Installer.
- Getestet: Emulator Android 5.1 (x86, Software-Emulation): Start, Verbindung, QR, Wiedergabe HLS, Tasten, Banner.
- Offen: echte Sticks; alte Zertifikatsspeicher (Fire OS 5) bei HTTPS-Streams; Autostart unter Fire OS 8; Webinterface-Bereiche ohne Wirkung ausblenden.
