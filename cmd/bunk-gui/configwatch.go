package main

// config.toml is watched: edits apply to the running window. Key bindings
// and the theme always reload (--theme keeps its theme, whose colours a
// [themes.NAME] table may change), as do the agents, new_dir, the rail's
// style and peek delay, hooks_hint, restore and [present]; the layout and
// the font apply when the file changed them (and no command-line flag set
// them). Turning restore on gives a window that started without it a slot.

import (
	"context"
	"log/slog"

	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
)

func (a *App) watchConfig() {
	if a.cfg.configFile == "" {
		return
	}
	mon, err := gio.NewFileForPath(a.cfg.configFile).MonitorFile(context.Background(), gio.FileMonitorWatchMoves)
	if err != nil {
		slog.Warn("config: not watching for changes", "path", a.cfg.configFile, "err", err)
		return
	}
	gen := 0
	gio.BaseFileMonitor(mon).ConnectChanged(func(_, _ gio.Filer, ev gio.FileMonitorEvent) {
		// Editors write in several steps: reload once things settle.
		gen++
		mine := gen
		coreglib.TimeoutAdd(150, func() bool {
			if mine == gen {
				a.reloadSettings()
			}
			return false
		})
	})
	a.cfgMonitor = mon
}

func (a *App) reloadSettings() {
	if a.finished {
		return
	}
	st, err := loadSettings(a.cfg.configFile)
	old := a.fileSettings
	a.fileSettings = st
	a.rep.Reloads++
	a.settings.Keys, a.settings.keymap, a.settings.was = st.Keys, st.keymap, st.was
	a.settings.Agents = st.Agents
	a.settings.NewDir = st.NewDir
	a.settings.Jobs = st.Jobs // jobs that start from now on
	a.settings.Present, a.settings.presentAuto = st.Present, st.presentAuto
	a.settings.RailStyle = st.RailStyle // refreshChrome's key holds it, so the rail redraws
	a.settings.RailPeekDelay = st.RailPeekDelay
	a.settings.HooksHint, a.settings.hooksHint = st.HooksHint, st.hooksHint
	a.settings.Restore, a.settings.restore = st.Restore, st.restore
	a.settings.RestoreScrollback, a.settings.restoreSB = st.RestoreScrollback, st.restoreSB
	if st.restore {
		a.startSaving() // a window that started with restore off saves from now on
	}
	a.settings.Theme, a.settings.Themes, a.settings.themes = st.Theme, st.Themes, st.themes
	if t, err := a.selectTheme(); err == nil {
		a.applyTheme(t)
	}
	a.settings.Notifications, a.settings.alerts = st.Notifications, st.alerts
	if (st.Font != old.Font || st.FontSize != old.FontSize || st.TextZoom != old.TextZoom) && a.cfg.font == "" {
		a.settings.Font, a.settings.FontSize, a.settings.TextZoom = st.Font, st.FontSize, st.TextZoom
		a.fontSize = st.startSize()
		a.fontDesc = a.font()
		for _, p := range a.panes {
			if p != nil && !p.removeOnce {
				p.queueRender()
			}
		}
	}
	if (st.Tabs != old.Tabs || st.RailOpen != old.RailOpen) && a.cfg.layout == "" {
		a.setLayout(st.Tabs, st.RailOpen)
	} else {
		a.buildChrome() // the menu and tooltips show the keys
	}
	if a.shortcutsWin != nil {
		a.shortcutsWin.refresh()
	}
	a.configErr = err
	if err != nil {
		a.toast("Settings: " + err.Error())
	}
}
