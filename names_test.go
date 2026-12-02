package main

import "testing"

func TestNormalizeLocale(t *testing.T) {
	for in, want := range map[string]string{"": "de", "de": "de", "DE-de": "de", "en": "en", "en_GB": "en", "fr": "de", "  en ": "en"} {
		if got := normalizeLocale(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestEveryNameExistsInBothLanguages(t *testing.T) {
	for k := range textDE {
		if textEN[k] == "" {
			t.Errorf("key %q lacks an English text", k)
		}
	}
	for k := range textEN {
		if textDE[k] == "" {
			t.Errorf("key %q lacks a German text", k)
		}
	}
	for _, m := range climateModes {
		if modeLabelsDE[m] == "" || modeLabelsEN[m] == "" {
			t.Errorf("mode %q lacks a label", m)
		}
	}
	for _, e := range hkrErrors {
		if errorLabelsDE[e] == "" || errorLabelsEN[e] == "" {
			t.Errorf("error %q lacks a label", e)
		}
	}
}

func TestNamesFollowTheSystemLanguage(t *testing.T) {
	if text("de", "home") != "Zuhause" || text("en", "home") != "Home" || text("", "reconnect") != "Neu verbinden" ||
		text("en-US", "reboot") != "Reboot" || text("de", "reboot") != "Neustart" {
		t.Error("names do not follow the language")
	}
	if modeLabels("de")["comfort"] != "Komfort" || modeLabels("en")["comfort"] != "Comfort" {
		t.Error("mode labels do not follow the language")
	}
}
