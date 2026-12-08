package appt

// OnClose registers a cleanup to run once, before the store closes, when
// the app quits. The UI registers the sessions it owns here — a terminal
// is a program the app started, and quitting should hang it up even
// though this package knows nothing of terminals. Safe from any
// goroutine.
func (a *App) OnClose(fn func()) {
	a.closeMu.Lock()
	a.closers = append(a.closers, fn)
	a.closeMu.Unlock()
}

// runClosers runs the registered cleanups once, first come first run.
func (a *App) runClosers() {
	a.closeMu.Lock()
	fns := a.closers
	a.closers = nil
	a.closeMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// Close stops the background work and closes the database.
//
// The background tasks are waited for first: an Apply still binding ports
// or an Import still writing rows would otherwise race the store closing
// underneath them at quit.
func (a *App) Close() {
	a.runClosers()
	a.Check.Stop()
	if a.watch != nil {
		a.watch.Stop()
	}
	if a.rates != nil {
		a.rates.Stop()
	}
	if a.conf != nil {
		a.conf.Stop()
	}
	_ = a.Eng.Stop()
	// A reply on its way ends with the window: its part is saved under
	// its conversation before the store closes.
	a.mu.Lock()
	a.cancelChatLocked()
	a.closing = true
	a.mu.Unlock()
	a.bg.Wait()
	if a.Store != nil {
		_ = a.Store.Close()
	}
}
