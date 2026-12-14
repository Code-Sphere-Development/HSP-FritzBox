package main

import "strings"

// defaultLocale is used when the core sends no or an unknown language.
const defaultLocale = "de"

// normalizeLocale reduces the system language sent by the core ("de", "en",
// perhaps "de-DE") to a supported one; anything else becomes "de".
func normalizeLocale(locale string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	if l == "de" || l == "en" {
		return l
	}
	return defaultLocale
}

// Display names by key, in the system language. Names containing %d or %s are
// completed with fmt.Sprintf by the caller.
var textDE = map[string]string{
	// router
	"router": "FRITZ!Box", "connected": "Internetverbindung", "external_ip": "Externe IPv4-Adresse",
	"external_ipv6": "Externe IPv6-Adresse", "rate_down": "Download-Rate", "rate_up": "Upload-Rate",
	"max_down": "Max. Verbindungsrate Download", "max_up": "Max. Verbindungsrate Upload",
	"total_received": "Empfangene Daten (gesamt)", "total_sent": "Gesendete Daten (gesamt)",
	"wan_uptime": "Verbindungsdauer", "uptime": "Betriebszeit der Box", "model": "Modell", "firmware": "Firmware",
	"update_available": "Update verfügbar",
	"dsl_down":         "DSL-Synchronisation Download", "dsl_up": "DSL-Synchronisation Upload",
	"dsl_margin_down": "DSL-Störabstand Download", "dsl_margin_up": "DSL-Störabstand Upload",
	"wlan": "WLAN %d", "wlan_24": "WLAN 2,4 GHz", "wlan_5": "WLAN 5 GHz", "wlan_6": "WLAN 6 GHz",
	"wlan_guest": "Gast-WLAN", "wlan_guest_n": "Gast-WLAN %d",
	"reconnect": "Neu verbinden", "reboot": "Neustart",
	// presence
	"home": "Zuhause", "ip": "IP-Adresse", "interface": "Verbindung",
	// smart home
	"switch": "Schalter", "light": "Licht", "power": "Leistung", "energy": "Energie", "voltage": "Spannung",
	"temperature": "Temperatur", "humidity": "Luftfeuchtigkeit", "climate": "Heizkörperregler",
	"battery": "Batterie", "window_open": "Fenster offen", "error_code": "Fehler", "alert": "Alarm",
	"button": "Taste %d", "boost": "Boost aktiv", "comfort_temperature": "Komforttemperatur", "eco_temperature": "Absenktemperatur",
}

var textEN = map[string]string{
	"router": "FRITZ!Box", "connected": "Internet connection", "external_ip": "External IPv4 address",
	"external_ipv6": "External IPv6 address", "rate_down": "Download rate", "rate_up": "Upload rate",
	"max_down": "Max. link rate down", "max_up": "Max. link rate up",
	"total_received": "Total received", "total_sent": "Total sent",
	"wan_uptime": "Connection uptime", "uptime": "Box uptime", "model": "Model", "firmware": "Firmware",
	"update_available": "Update available",
	"dsl_down":         "DSL sync rate down", "dsl_up": "DSL sync rate up",
	"dsl_margin_down": "DSL noise margin down", "dsl_margin_up": "DSL noise margin up",
	"wlan": "Wi-Fi %d", "wlan_24": "Wi-Fi 2.4 GHz", "wlan_5": "Wi-Fi 5 GHz", "wlan_6": "Wi-Fi 6 GHz",
	"wlan_guest": "Guest Wi-Fi", "wlan_guest_n": "Guest Wi-Fi %d",
	"reconnect": "Reconnect", "reboot": "Reboot",
	"home": "Home", "ip": "IP address", "interface": "Connection",
	"switch": "Switch", "light": "Light", "power": "Power", "energy": "Energy", "voltage": "Voltage",
	"temperature": "Temperature", "humidity": "Humidity", "climate": "Thermostat",
	"battery": "Battery", "window_open": "Window open", "error_code": "Error", "alert": "Alarm",
	"button": "Button %d", "boost": "Boost active", "comfort_temperature": "Comfort temperature", "eco_temperature": "Eco temperature",
}

// text returns the name with the given key in the locale (normalized here).
func text(locale, key string) string {
	if normalizeLocale(locale) == "en" {
		return textEN[key]
	}
	return textDE[key]
}

// Climate modes: the raw values are what states, commands and automations
// use; the labels only change how they are shown.
var climateModes = []string{"off", "heat", "comfort", "eco", "on"}

var modeLabelsDE = map[string]string{
	"off": "Aus", "heat": "Heizen", "comfort": "Komfort", "eco": "Absenken", "on": "Voll geöffnet",
}

var modeLabelsEN = map[string]string{
	"off": "Off", "heat": "Heat", "comfort": "Comfort", "eco": "Eco", "on": "Fully open",
}

func modeLabels(locale string) map[string]any {
	src := modeLabelsDE
	if normalizeLocale(locale) == "en" {
		src = modeLabelsEN
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// Thermostat error codes of the interface (<errorcode>), as raw values and
// their texts.
var hkrErrors = []string{"none", "no_adaptation", "valve_stroke_short", "no_valve_movement",
	"installing", "installation_mode", "adapting"}

var errorLabelsDE = map[string]string{
	"none": "Kein Fehler", "no_adaptation": "Keine Adaptierung möglich", "valve_stroke_short": "Ventilhub zu kurz oder Batterie schwach",
	"no_valve_movement": "Keine Ventilbewegung möglich", "installing": "Installation wird vorbereitet",
	"installation_mode": "Installationsmodus", "adapting": "Passt sich dem Ventilhub an",
}

var errorLabelsEN = map[string]string{
	"none": "No error", "no_adaptation": "No adaptation possible", "valve_stroke_short": "Valve stroke too short or battery weak",
	"no_valve_movement": "No valve movement possible", "installing": "Installation is being prepared",
	"installation_mode": "Installation mode", "adapting": "Adapting to the valve stroke",
}

func errorLabels(locale string) map[string]any {
	src := errorLabelsDE
	if normalizeLocale(locale) == "en" {
		src = errorLabelsEN
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}
