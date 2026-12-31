//go:build darwin || windows

package main

// Each setter is independent. A title change must not repeat a visibility,
// tooltip or enabled-state write (all can enter native code synchronously).
type menuNative interface {
	SetTitle(string)
	SetTooltip(string)
	Hide()
	Show()
	Disable()
	Enable()
}

type menuRow struct {
	native           menuNative
	title, tooltip   string
	visible, enabled bool
}

func newMenuRow(native menuNative, title, tooltip string) *menuRow {
	return &menuRow{native: native, title: title, tooltip: tooltip, visible: true, enabled: true}
}

func (m *menuRow) SetTitle(value string) {
	if m.title != value {
		m.native.SetTitle(value)
		m.title = value
	}
}

func (m *menuRow) SetTooltip(value string) {
	if m.tooltip != value {
		m.native.SetTooltip(value)
		m.tooltip = value
	}
}

func (m *menuRow) Hide() {
	if m.visible {
		m.native.Hide()
		m.visible = false
	}
}

func (m *menuRow) Show() {
	if !m.visible {
		m.native.Show()
		m.visible = true
	}
}

func (m *menuRow) Disable() {
	if m.enabled {
		m.native.Disable()
		m.enabled = false
	}
}

func (m *menuRow) Enable() {
	if !m.enabled {
		m.native.Enable()
		m.enabled = true
	}
}
