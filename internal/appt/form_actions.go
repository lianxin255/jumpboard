package appt

import (
	"fmt"

	"github.com/lianxin255/jumpboard/internal/model"
	"github.com/lianxin255/jumpboard/internal/nginx"
	"strings"
)

// OpenForm opens the mapping form, empty or filled from m.
func (a *App) OpenForm(m *model.Mapping) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.formEdit = m
	if m != nil {
		a.form = FormFromMapping(*m)
	} else {
		a.form = NewForm()
	}
	a.formErrs = nil
	a.formPortFix = 0
	a.formOpen = true
}

// OpenNewFormFrom opens an empty form prefilled from an existing value.
//
// The draft from a model is untrusted and has no ID: it starts a new
// mapping, going through the same validation a typed one does. Opening it
// as an edit would try to update a row that does not exist.
func (a *App) OpenNewFormFrom(m model.Mapping) {
	m.ID = ""
	a.mu.Lock()
	defer a.mu.Unlock()
	a.formEdit = nil
	a.form = FormFromMapping(m)
	a.formErrs = nil
	a.formPortFix = 0
	a.formOpen = true
}

// OpenDraftForm opens the form for a draft, as an edit when the draft
// changes an existing rule.
//
// A create draft has no row behind it and opens as a new mapping. An
// update draft does: opening it as a new one would save a second copy of
// the rule instead of changing the rule the user is looking at.
func (a *App) OpenDraftForm(d AIDraft) {
	if d.Operation != "update" || d.Original == nil {
		a.OpenNewFormFrom(d.Mapping)
		return
	}
	original := *d.Original
	a.mu.Lock()
	defer a.mu.Unlock()
	a.formEdit = &original
	a.form = FormFromMapping(d.Mapping)
	a.formErrs = nil
	a.formPortFix = 0
	a.formOpen = true
}

// OpenFormFromTemplate opens the form prefilled by a template.
func (a *App) OpenFormFromTemplate(t model.Template) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.formEdit = nil
	a.form = FormFromTemplate(t)
	a.formErrs = nil
	a.formPortFix = 0
	a.formOpen = true
}

// FormOpen reports whether the form is up, and returns its values.
func (a *App) FormState() (open bool, editing *model.Mapping, f FormValues, errs map[string]string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.formOpen, a.formEdit, a.form, a.formErrs
}

// FormOpen reports whether the mapping form is up, for the shortcuts.
func (a *App) FormOpen() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.formOpen
}

// SetForm stores the values the inputs edited.
//
// The frame writes the form it just bound the inputs to, so that the next
// frame builds from what the user typed. Saving reads it from another
// goroutine, hence the lock.
func (a *App) SetForm(f FormValues) {
	a.mu.Lock()
	a.form = f
	a.mu.Unlock()
}

// CloseForm hides the form.
func (a *App) CloseForm() {
	a.mu.Lock()
	a.formOpen, a.formEdit = false, nil
	a.mu.Unlock()
}

// SaveForm validates the form and stores the mapping.
func (a *App) SaveForm() error {
	// Work on a copy: the frame replaces the form on every keystroke.
	a.mu.Lock()
	f := a.form
	edit := a.formEdit
	wasOpen := a.formOpen
	a.mu.Unlock()
	if !wasOpen {
		return nil
	}

	m, errs, ok := f.Validate()

	// A listen port that passed the numeric check can still be taken by
	// another mapping or another program: say who sits on it and offer the
	// nearest free port, so the failure reads as an answer instead of a
	// bind error the user would have to investigate on their own.
	var excludeID string
	if edit != nil {
		excludeID = edit.ID
	}
	portTaken := errs["ListenPort"] == "" && m.ListenPort != 0
	var portFix int
	if portTaken {
		why, fix := a.probeListenPort(m.ListenPort, m.Protocol, excludeID)
		if why != "" {
			if existing := errs["ListenPort"]; existing != "" {
				errs["ListenPort"] = existing + "；" + why
			} else {
				errs["ListenPort"] = why
			}
			portFix = fix
		}
	}
	ok = len(errs) == 0

	a.mu.Lock()
	a.formErrs = errs
	a.formPortFix = portFix
	a.mu.Unlock()
	if !ok {
		a.notify()
		return fmt.Errorf("表单有 %d 处需要修正", len(errs))
	}
	if edit != nil {
		m.ID = edit.ID
		m.HealthStatus = edit.HealthStatus
		m.CreatedAt = edit.CreatedAt
		m.SortOrder = edit.SortOrder
		if err := a.Store.UpdateMapping(m); err != nil {
			return err
		}
		a.Log.Info("修改映射「%s」", m.Name)
	} else {
		if _, err := a.Store.CreateMapping(a.ActiveWorkspace(), m); err != nil {
			return err
		}
		a.Log.Info("新建映射「%s」", m.Name)
	}
	a.mu.Lock()
	a.formErrs = nil
	a.formPortFix = 0
	a.mu.Unlock()
	a.CloseForm()
	// A saved rule whose extra directives the generator will leave out says
	// so now, not only after an apply the user may not reach today.
	if dropped := nginx.DroppedLines(m); len(dropped) > 0 {
		lines := make([]string, 0, len(dropped))
		for _, d := range dropped {
			lines = append(lines, d.Line)
		}
		a.setStatus(fmt.Sprintf("已保存「%s」，但 %d 行额外指令不会被写入配置：%s",
			m.Name, len(lines), strings.Join(lines, "、")), false)
	} else {
		a.setStatus(fmt.Sprintf("已保存「%s」，点“应用配置”后生效", m.Name), false)
	}
	a.markDirty()
	return nil
}

// SaveFormAndApply saves the form and immediately applies the configuration,
// which is the one-step path for "make this forward live now".
func (a *App) SaveFormAndApply() error {
	if err := a.SaveForm(); err != nil {
		return err
	}
	return a.Apply()
}

// UpstreamHostSuggestions lists the upstream hosts already in use, for
// the form's autocomplete: an internal network has a handful of servers
// and typing their names by hand is the form's most repetitive step. The
// suggestions come from the active scene — a rule written in one scene
// is no reason for another scene's form to whisper its hosts.
func (a *App) UpstreamHostSuggestions() []string {
	mappings, err := a.Store.ListMappings(a.ActiveWorkspace())
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, 16)
	for _, m := range mappings {
		h := m.UpstreamHost
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, h)
		if len(out) >= 20 {
			break
		}
	}
	return out
}
