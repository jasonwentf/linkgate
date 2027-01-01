//go:build darwin || windows

package main

import (
	"strings"
	"sync/atomic"
)

type trayLanguage string

const (
	trayLanguageSystem  trayLanguage = "system"
	trayLanguageChinese trayLanguage = "zh-Hans"
	trayLanguageEnglish trayLanguage = "en"
)

// The tray loop publishes the resolved language for native alerts and workers.
// The zero value retains the existing Chinese CLI/Windows behavior.
var trayEnglish atomic.Bool

func trayCopy(zh, en string) string {
	if trayEnglish.Load() {
		return en
	}
	return zh
}

func parseTrayLanguage(value string) trayLanguage {
	switch trayLanguage(value) {
	case trayLanguageChinese, trayLanguageEnglish:
		return trayLanguage(value)
	default:
		return trayLanguageSystem
	}
}

func resolveTrayLanguage(selection trayLanguage, preferred func() []string) trayLanguage {
	if selection == trayLanguageChinese || selection == trayLanguageEnglish {
		return selection
	}
	for _, lang := range preferred() {
		parts := strings.FieldsFunc(strings.ToLower(lang), func(r rune) bool { return r == '-' || r == '_' })
		if len(parts) == 0 {
			continue
		}
		switch parts[0] {
		case "en":
			return trayLanguageEnglish
		case "zh":
			simplified := true
			for _, subtag := range parts[1:] {
				switch subtag {
				case "hans":
					return trayLanguageChinese
				case "hant", "tw", "hk", "mo":
					simplified = false
				}
			}
			if simplified {
				return trayLanguageChinese
			}
		}
	}
	return trayLanguageEnglish
}

type trayLanguageStore struct {
	load      func() string
	save      func(string)
	preferred func() []string
}

type trayLanguagePreference struct {
	store     trayLanguageStore
	selection trayLanguage
	effective trayLanguage
}

func newTrayLanguagePreference(store trayLanguageStore) trayLanguagePreference {
	p := trayLanguagePreference{store: store, selection: parseTrayLanguage(store.load())}
	p.refresh()
	return p
}

func (p *trayLanguagePreference) refresh() bool {
	effective := resolveTrayLanguage(p.selection, p.store.preferred)
	if p.effective == effective {
		return false
	}
	p.effective = effective
	return true
}

func (p *trayLanguagePreference) choose(selection trayLanguage) bool {
	if p.selection == selection {
		return false
	}
	p.selection = selection
	p.store.save(string(selection))
	p.refresh()
	return true
}
