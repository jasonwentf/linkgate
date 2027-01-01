//go:build darwin || windows

package main

// Only the macOS AppKit bridge registers a preference store.
var loadTrayLanguage func() trayLanguageStore

var trayLanguageOptions = [...]trayLanguage{trayLanguageSystem, trayLanguageChinese, trayLanguageEnglish}

type trayMenuCheck interface {
	Checked() bool
	Check()
	Uncheck()
}

type trayLanguageOption struct {
	*trayMenuRow
	check trayMenuCheck
}

type trayLanguageMenu struct {
	preference trayLanguagePreference
	root       *trayMenuRow
	options    [3]trayLanguageOption
}

func (t *tray) setupLanguage() {
	if loadTrayLanguage == nil {
		return
	}
	t.language = &trayLanguageMenu{preference: newTrayLanguagePreference(loadTrayLanguage())}
	t.language.publish()
}

func (m *trayLanguageMenu) publish() {
	trayEnglish.Store(m.preference.effective == trayLanguageEnglish)
}

func (t *tray) addLanguageMenu() {
	m := t.language
	if m == nil {
		return
	}
	m.root = addTrayMenu(trayCopy("语言", "Language"), "")
	titles := m.titles()
	for i, value := range trayLanguageOptions {
		item := m.root.item.AddSubMenuItemCheckbox(titles[i], "", m.preference.selection == value)
		m.options[i] = trayLanguageOption{wrapTrayMenu(item, titles[i], ""), item}
	}
}

func (m *trayLanguageMenu) titles() [3]string {
	return [3]string{trayCopy("跟随系统", "Follow System"), "简体中文", "English"}
}

func (m *trayLanguageMenu) clicks() (system, chinese, english <-chan struct{}) {
	if m == nil {
		return nil, nil, nil
	}
	return m.options[0].ClickedCh, m.options[1].ClickedCh, m.options[2].ClickedCh
}

func (t *tray) addBilingualMenu(zh, en, tipZH, tipEN string) *trayMenuRow {
	row := addTrayMenu(trayCopy(zh, en), trayCopy(tipZH, tipEN))
	if t.language != nil {
		t.localizedRows = append(t.localizedRows, func() {
			row.SetTitle(trayCopy(zh, en))
			row.SetTooltip(trayCopy(tipZH, tipEN))
		})
	}
	return row
}

func (t *tray) updateLanguage(selection trayLanguage) {
	m := t.language
	if m == nil {
		return
	}
	previous := m.preference.effective
	if selection == "" {
		if !m.preference.refresh() {
			return
		}
	} else if !m.preference.choose(selection) {
		return
	}
	m.publish()
	m.root.SetTitle(trayCopy("语言", "Language"))
	titles := m.titles()
	for i, value := range trayLanguageOptions {
		row := m.options[i]
		row.SetTitle(titles[i])
		setMenuCheck(row.check, value == m.preference.selection)
	}
	if previous == m.preference.effective {
		return // A new selection can resolve to the same display language.
	}
	for _, redraw := range t.localizedRows {
		redraw()
	}
	t.redrawConnectionCopy()
	t.renderRestoreNotice()
	t.renderUpdate(t.lastUpdate)
}

func setMenuCheck(item trayMenuCheck, checked bool) {
	if item.Checked() == checked {
		return
	}
	if checked {
		item.Check()
	} else {
		item.Uncheck()
	}
}
