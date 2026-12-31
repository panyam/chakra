package host

// SessionSettings are the settings that a slash command can change and every
// client shows.
type SessionSettings struct {
	// ModelLabel is App.ModelLabel.
	ModelLabel string
	// ActiveProvider is the connection /provider selected, and empty in an
	// App with one fixed model.
	ActiveProvider string
	// ApprovalMode is the mode /approve sets, such as "ask", and empty with
	// no approval gate.
	ApprovalMode string
}

// Settings returns the session's settings now. A client that attaches reads
// them here, and follows HostSessionUpdated for changes.
func (a *App) Settings() SessionSettings {
	_, active := a.Providers()
	s := SessionSettings{ModelLabel: a.ModelLabel(), ActiveProvider: active}
	if a.approval != nil {
		s.ApprovalMode = approvalModeName(a.approval.DefaultMode())
	}
	return s
}

// announceUpdate emits a HostSessionUpdated. The lock keeps the settings and
// the event together, so when two clients change something at once, the last
// event has the settings that hold.
func (a *App) announceUpdate(what string, by DispatchOptions) {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	s := a.Settings()
	a.emit(HostEvent{Kind: HostSessionUpdated, Message: what, Settings: &s, By: by.By, ClientMessageID: by.ClientMessageID})
}

func runChanged(id string) string { return "session: " + id }

// UpdateText is a HostSessionUpdated as one line, such as "model: claude (from
// phone)".
func (ev HostEvent) UpdateText() string {
	if ev.By == "" {
		return ev.Message
	}
	return ev.Message + " (from " + ev.By + ")"
}
