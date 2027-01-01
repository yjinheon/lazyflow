package main

import (
	"fmt"

	"github.com/rivo/tview"
)

// CopyText copies all the text the active tab shows.
func (a *taskActions) CopyText() {
	status, text := a.layout.StatusBar(), ""
	switch a.store.ActiveTab() {
	case "logs":
		text = a.logs.CopyText()
	case "tasks":
		if !a.layout.Tasks().IsGridMode() {
			text = a.logs.CopyText() // the preview below the tasks
		}
	case "code":
		text = a.layout.Code().CopyText()
	case "connections":
		text = a.layout.Connections().CopyText()
	case "variables":
		text = a.layout.Variables().CopyText()
	case "config":
		text = a.layout.Config().CopyText()
	default:
		status.SetStatus("[yellow]y copies logs, code, connections, variables and config. Y copies an address.[-]")
		return
	}
	if text == "" {
		status.SetStatus("[yellow]Nothing to copy here.[-]")
		return
	}
	sent, truncated, err := a.copy(text)
	if err != nil {
		status.SetError("copy: " + tview.Escape(err.Error()))
		return
	}
	size := fmt.Sprintf("%d bytes", sent)
	if sent >= 1024 {
		size = fmt.Sprintf("%.1f KB", float64(sent)/1024)
	}
	if truncated {
		size = "only the last " + size
	}
	// The terminal does not say whether it accepted the text.
	status.SetStatus("[green]Sent to the clipboard:[-] " + size)
}
