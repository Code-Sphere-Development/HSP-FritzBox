# HSP-FritzBox

FRITZ!Box-Plugin für HomeSphere. Es bringt eine AVM-FRITZ!Box nach HomeSphere: Zustand und Datenverkehr des Routers, die
Anwesenheit ausgewählter Geräte im Heimnetz, die WLAN-Schalter und die an der Box angemeldeten FRITZ!Smart-Home-Geräte (DECT).
Plugin-ID: `fritzbox`. Die Werte lassen sich auf Dashboards zeigen und in Automationen verwenden.

## Was es kann

| In HomeSphere | Herkunft |
|---|---|
| Gerät **FRITZ!Box**: Internetverbindung (an/aus), externe IPv4- und IPv6-Adresse, Download-/Upload-Rate, maximale Verbindungsrate, empfangene/gesendete Datenmenge gesamt, Verbindungsdauer, Betriebszeit der Box, Modell, Firmware, Update verfügbar | TR-064 (`WANIPConnection`/`WANPPPConnection`, `WANCommonInterfaceConfig`, `DeviceInfo`, `UserInterface`) |
| DSL-Werte (Synchronisation, Störabstand) | TR-064 `WANDSLInterfaceConfig`, nur wenn die Box den Dienst meldet |
| Schalter **WLAN 2,4 GHz / 5 GHz / 6 GHz** und **Gast-WLAN** | TR-064 `WLANConfiguration:n` |
| Tasten **Neu verbinden** und **Neustart** | TR-064 `ForceTermination`, `DeviceConfig:Reboot` |
| Je **verfolgtem Gerät** ein Gerät mit Sensor **Zuhause** (und IP-Adresse und Verbindung als Diagnose) | TR-064 `Hosts` |
| Je **Smart-Home-Gerät** ein Gerät: Steckdosen, Heizkörperregler, Temperatur-/Luftfeuchtesensoren, Taster, Lampen, Alarmsensoren | AHA-HTTP-Schnittstelle (`homeautoswitch.lua`) |

Namen und Beschriftungen (auch die der Heizungs-Modi) folgen der Systemsprache (de/en). Die Rohwerte in Zuständen, Befehlen und
Automationen bleiben davon unberührt.

### Router-Werte

| Sensor | Einheit | Bemerkung |
|---|---|---|
| Download-/Upload-Rate | Mbit/s | aktuelle Rate (`GetAddonInfos`), Messwert |
| Max. Verbindungsrate Download/Upload | Mbit/s | `GetCommonLinkProperties` |
| Empfangene/Gesendete Daten (gesamt) | GB | wächst stetig (`total_increasing`); die Box setzt den Zähler bei jeder neuen Verbindung zurück |
| Verbindungsdauer, Betriebszeit der Box | s | |
| Externe IPv4-/IPv6-Adresse, Modell, Firmware | Text | Diagnose: standardmäßig deaktiviert, ein Administrator kann sie einschalten |
| Update verfügbar | an/aus | `UpgradeAvailable` der Box |

Ist die Internetverbindung getrennt, ist die externe Adresse „nicht verfügbar“ (Grund `disconnected`), nie `0.0.0.0`. Die IPv6-Adresse
erscheint erst, wenn die Box eine liefert. **Neu verbinden** und **Neustart** sind Diagnose-Tasten und damit zunächst abgeschaltet; wer
sie freischaltet, sollte sie im Kern als sicherheitsrelevant markieren (das Plugin kann dieses Kennzeichen nicht selbst setzen).

### Anwesenheit

Das Plugin legt **kein** Gerät für jeden Teilnehmer des Heimnetzes an, sondern nur für die Einträge der Einstellung
`presence_devices` (MAC-Adresse oder Host-Name, ein Eintrag je Zeile). Es fragt die Box auch nur nach diesen Geräten; Namen, Adressen
oder Zustände anderer Geräte werden weder gespeichert noch veröffentlicht. Für Einträge mit Host-Namen liest es einmal die Hostliste
der Box (Eintrag für Eintrag) und merkt sich nur die Treffer; ein unbekannter Name wird alle fünf Minuten erneut gesucht und ist bis
dahin „nicht verfügbar“ (Grund `unknown_host`).

Der Sensor **Zuhause** ist „an“, solange die Box das Gerät als aktiv meldet, und bleibt nach dem Verschwinden noch
`consider_home_seconds` (Standard 180 s) an: Smartphones verlassen das WLAN zum Stromsparen kurz. Ist die Box selbst nicht erreichbar,
meldet das Plugin „nicht verfügbar“ und nicht „abwesend“. Als Diagnose stehen die IP-Adresse und die Verbindungsart (LAN, WLAN,
Powerline) bereit. Das WLAN-Band meldet TR-064 nicht.

### Smart Home

| Gerät (Funktionsmaske) | Fähigkeiten |
|---|---|
| Steckdose (z. B. FRITZ!DECT 200/210) | Schalter (Darstellung Steckdose), Leistung (W), Energie (Wh, `total_increasing`), Spannung (V), Temperatur |
| Heizkörperregler (FRITZ!DECT 301/302) | Klima (Ist-/Solltemperatur, Modus), Fenster offen, Boost aktiv, Komfort- und Absenktemperatur (°C), Batterie (%), Fehler (Diagnose) |
| Temperatur-/Luftfeuchtesensor, Repeater | Temperatur, Luftfeuchtigkeit |
| Taster (FRITZ!DECT 400/440) | je Taste ein Ereignis `press`, Batterie, ggf. Temperatur und Luftfeuchtigkeit |
| Lampe (an/aus, Helligkeit) | Licht mit Helligkeit |
| Alarmsensor (HAN-FUN) | Alarm |
| Sonstiges an/aus-Gerät (HAN-FUN) | Schalter |

Jedes Smart-Home-Gerät meldet zusätzlich seine **Firmware** (Diagnose), sofern die Box sie liefert. Die Komfort-/Absenktemperatur der Heizkörperregler
ist ein eigener Sensor; steht in der Box „aus/an“ (253/254) statt einer Temperatur, ist der Wert unbekannt.

Die Heizkörperregler kennen vier Zustände und einen Sollwert in halben Grad (8–28 °C); das Plugin bildet sie so ab:

| Modus | Bedeutung | Befehl |
|---|---|---|
| `off` (Aus) | Soll 253: Ventil geschlossen | `set_mode off` |
| `on` (Voll geöffnet) | Soll 254: Ventil dauerhaft offen | `set_mode on` |
| `comfort` (Komfort) | der Sollwert entspricht der Komforttemperatur der Zeitschaltung | `set_mode comfort` setzt diese Temperatur |
| `eco` (Absenken) | der Sollwert entspricht der Absenktemperatur | `set_mode eco` setzt diese Temperatur |
| `heat` (Heizen) | jeder andere Sollwert | `set_mode heat` behält einen gesetzten Sollwert, nach `off`/`on` setzt es die Komforttemperatur |

`set_target_temperature` nimmt 8 bis 28 °C und rundet auf halbe Grad. Die Box kennt „Komfort“ und „Absenken“ nur als Temperaturen: hat
der Nutzer einen manuellen Sollwert gleich der Komforttemperatur gewählt, zeigt das Plugin `comfort`.

Taster melden nur den Zeitpunkt des letzten Drucks. Das Plugin erkennt einen Druck daran, dass er sich zwischen zwei Abfragen ändert:
bei einem Intervall von 30 s kommt ein Ereignis also mit bis zu 30 s Verzögerung, mehrere Drücke dazwischen zählen als einer, und
einen langen Druck kann es nicht von einem kurzen unterscheiden. Beim Start ist der letzte Druck die Ausgangslage und löst nichts aus.

Geräte, die die Box als „nicht verbunden“ meldet, sind „nicht verfügbar“ (Grund `no_response`). Verschwindet ein Gerät aus der Liste
der Box, entfernt das Plugin es nach zwei vollständigen Abfragen in Folge; ein fehlgeschlagener Abruf entfernt nichts.

## Installation

In HomeSphere unter **Verwaltung → Erweiterungen → Plugins → Von GitHub installieren** die Repo-URL
`https://github.com/Code-Sphere-Development/HSP-FritzBox` eintragen. HomeSphere lädt das Paket des neuesten Releases für die eigene
Plattform (linux/amd64, linux/arm64 oder darwin/arm64 für die Entwicklung auf dem Mac), installiert es deaktiviert und sucht danach alle
6 Stunden nach neuen Releases. Die Pakete sind nicht signiert: nur aus diesem Repo installieren.

## Einrichtung

### 1. Benutzer in der FRITZ!Box anlegen

Das Plugin braucht einen eigenen Benutzer, nicht das Hauptkennwort der Box. (Die genauen Bezeichnungen hängen von der FRITZ!OS-Version
ab.)

1. In der FRITZ!Box-Oberfläche **System → FRITZ!Box-Benutzer → Benutzer hinzufügen** wählen, z. B. Name `homesphere`, ein langes
   Kennwort.
2. Berechtigungen: **FRITZ!Box Einstellungen** und **Smart Home** einschalten. Die übrigen (Sprachnachrichten, NAS, VPN …) bleiben aus,
   ebenso **Zugang auch aus dem Internet erlaubt**.
3. Die Zugangsdaten werden nur im lokalen Netz verwendet.

Ohne „FRITZ!Box Einstellungen“ antwortet TR-064 mit „Action not authorized“ (606), ohne „Smart Home“ die AHA-Schnittstelle mit 403; das
Plugin zeigt beides als Fehler „no_permission“ an den betroffenen Werten.

### 2. TR-064 freigeben

Unter **Heimnetz → Netzwerk → Netzwerkeinstellungen → Weitere Einstellungen → Heimnetzfreigaben** die Option **Zugriff für Anwendungen
zulassen** (TR-064) einschalten. Ist sie aus, liefert die Box `tr64desc.xml` nicht, und das Plugin meldet „is TR-064 enabled on the
box?“. Für Smart Home ist keine Freigabe nötig; die AHA-Schnittstelle ist immer da, sobald die Box Smart-Home-Geräte unterstützt.

### 3. Plugin konfigurieren und aktivieren

In der Verwaltung unter Plugins → FRITZ!Box:

| Einstellung | Bedeutung |
|---|---|
| `host` | Host-Name oder IP der Box, Standard `fritz.box` (kein `http://`, kein Port) |
| `username` | Benutzername aus Schritt 1. Leer nur bei einer Box, die ausschließlich mit Kennwort geschützt ist; dann verwendet das Plugin für TR-064 den Namen `admin`. Ab FRITZ!OS 7.24 gibt es Anmeldungen ohne Benutzernamen nicht mehr |
| `password` | Kennwort (der Kern versiegelt es; es wird nie geloggt oder veröffentlicht) |
| `use_tls` | verschlüsselt verbinden: TR-064 auf Port 49443, Smart Home über https (Port 443) |
| `verify_tls` | Zertifikat prüfen. Standard aus, weil die Box ein eigenes Zertifikat nutzt; gilt nur mit `use_tls` |
| `poll_seconds` | Abfrageintervall, 10–3600, Standard 30 |
| `presence` | Anwesenheit der Liste erfassen, Standard an |
| `presence_devices` | die verfolgten Geräte (MAC-Adresse oder Host-Name, je Zeile eines); leer = keine |
| `consider_home_seconds` | Karenzzeit, 0–3600, Standard 180 |
| `smarthome` | Smart-Home-Geräte einbinden, Standard an |

Ohne `use_tls` laufen die Anmeldungen als Challenge-Response (Digest bei TR-064, PBKDF2 bei Smart Home): das Kennwort geht nicht im
Klartext über das Netz, die übrigen Daten aber unverschlüsselt. Im Heimnetz ist das üblich; für alles darüber hinaus `use_tls`
einschalten.

Ein Abfragezyklus braucht etwa zwölf TR-064-Anfragen, eine für die Geräteliste und je eine pro verfolgtem Gerät. Beim Start prüft das
Plugin sofort, ob es sich anmelden kann: ein abgelehntes Kennwort steht im Status des Plugins als „authentication failed“, die Werte
sind „nicht verfügbar“ (Grund `auth_failed`). Die Plugin-Aktionen (nur Administratoren) sind `status` (konfiguriert, verbunden, letzter
Fehler im Klartext, letzte erfolgreiche Abfrage) und `refresh` (sofort abfragen).

## Verhalten bei Fehlern

* Jede Anfrage hat eine Frist (15 s), Antworten sind auf 4 MiB begrenzt, Weiterleitungen folgt das Plugin nie (die Zugangsdaten gingen
  sonst dorthin mit), und die Proxy-Einstellungen der Umgebung werden ignoriert.
* Ein einzelner fehlgeschlagener Abruf lässt die Werte stehen; erst der dritte in Folge macht sie „nicht verfügbar“. Ein abgelehntes
  Kennwort, ein fehlendes Recht oder eine nicht unterstützte Aktion wirken sofort und nur auf die betroffenen Werte.
* Ein Fehler wird einmal geloggt und noch einmal, wenn es wieder funktioniert, nicht bei jeder Abfrage.
* Sperrt die Box die Anmeldung nach Fehlversuchen (`BlockTime`), wartet das Plugin bis zum nächsten Intervall.
* Kennwort, Digest-Nonce und -Antwort sowie die Session-ID erscheinen in keinem Log, keinem Fehler und keinem veröffentlichten Wert.
* Befehle aktualisieren den Zustand sofort und noch einmal nach 3 s (die Box zeigt manche Änderungen, etwa am WLAN, verzögert).
* Beim Beenden meldet sich das Plugin von der Smart-Home-Sitzung ab (die Box hält nur wenige Sitzungen vor, eine ungenutzte läuft nach
  20 Minuten von selbst ab).

## Grenzen

* **Kein Rollladen, keine Gruppen.** Rollläden (Funktionsbit 18) und Gruppen der Box bildet das Plugin nicht ab: die Bedeutung der
  Position (0 % offen oder geschlossen) ist im Dokument der Schnittstelle nicht eindeutig. Lampen unterstützen an/aus und Helligkeit,
  keine Farbe.
* **Das WLAN-Band der Anwesenheit fehlt.** TR-064 liefert je Gerät nur LAN, WLAN oder Powerline, nicht das Band.
* **Die Temperatur kommt unverändert von der Box.** Den Kalibrier-Offset des Sensors addiert das Plugin nicht dazu.
* **Eine Box, ein Plugin.** Mehrere Boxen bräuchten mehrere Instanzen des Plugins.
* **Leistung und Spannung** der Steckdosen aktualisiert die Box nur etwa alle zwei Minuten; häufigeres Abfragen ändert daran nichts.
* **Der Datenzähler** der Box zählt ab der letzten Einwahl; das Plugin glättet das nicht.

## Entwicklung

```sh
make build          # baut plugin/plugin-fritzbox
make test           # go test ./...
make check          # baut und prüft das Paket mit dem smarthome-Werkzeug des Kerns (SMARTHOME=pfad/zu/smarthome)
make package        # Pakete für linux/amd64 und linux/arm64 in dist/
```

Die Tests laufen gegen `httptest`-Fakes der Box (TR-064 mit echter Digest-Prüfung, AHA mit den Anmeldevektoren aus AVMs Dokument),
ohne dass je eine echte FRITZ!Box angesprochen wird. `go.work` (nicht eingecheckt) verweist für die Entwicklung auf das SDK im lokalen
HomeSphere-Checkout.

## Release

Ein Tag `v<version>` (gleich der Version in `plugin/plugin.yaml`) löst den Workflow `.github/workflows/release.yml` aus: er testet, baut
die Pakete für linux/amd64, linux/arm64 und darwin/arm64 und hängt sie an das GitHub-Release.

## Logo

Das Logo (`plugin/ui/logo.svg`) stammt von [Simple Icons](https://simpleicons.org) (CC0). Die Marke gehört ihrem jeweiligen Inhaber; die Nutzung des Logos bedeutet keine Verbindung zum Inhaber.
