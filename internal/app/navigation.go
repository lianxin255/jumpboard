package app

// Page returns the page shown.
func (a *App) Page() Page { return a.page }

// SetPage switches the page and refreshes what it shows.
func (a *App) SetPage(p Page) {
	a.page = p
	a.notify()
}

// TemplatePickerOpen reports whether the template picker is up.
func (a *App) TemplatePickerOpen() bool { return a.templateOpen }

// SetTemplatePicker shows or hides the template picker.
func (a *App) SetTemplatePicker(open bool) { a.templateOpen = open }

// ConfirmState returns the pending question.
func (a *App) ConfirmState() *Confirm { return a.confirm }

// Ask shows a question, whose action runs when the user accepts.
func (a *App) Ask(c *Confirm) { a.confirm = c }

// ResolveConfirm answers the question; ok runs its action.
func (a *App) ResolveConfirm(ok bool) {
	c := a.confirm
	a.confirm = nil
	if !ok || c == nil || c.Run == nil {
		a.notify()
		return
	}
	action := ""
	if c.Destructive {
		action = "service"
	}
	a.runBackground(action, c.Run, false, nil)
}

// ConfViewOpen reports whether the read-only current-configuration
// viewer is open on the settings page.
func (a *App) ConfViewOpen() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.confViewOpen
}

// SetConfViewOpen opens or closes the configuration viewer. The config it
// shows is generated fresh each frame from the rules as they are, so
// nothing is cached here.
func (a *App) SetConfViewOpen(open bool) {
	a.mu.Lock()
	a.confViewOpen = open
	a.mu.Unlock()
	a.notify()
}
