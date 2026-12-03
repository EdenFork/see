package app

import (
	"see/internal/langserver"
	"see/internal/languages"
)

func (a *App) swiftServerIndex() int {
	for i := range a.customLSPSpecs {
		if a.customCovers[i] != nil && a.customCovers[i]("file.swift") {
			return i
		}
	}
	return -1
}

func (a *App) swiftServerActive() bool {
	idx := a.swiftServerIndex()
	if idx < 0 {
		return false
	}
	m := a.customLSPs[idx]
	if m == nil {
		return false
	}
	state, _ := m.Status()
	return state == langserver.Ready || state == langserver.Starting || state == langserver.Degraded
}

// restartSwiftLSP stops the active Swift language server, clears stale Swift
// diagnostics, and starts a fresh server so SourceKit-LSP picks up updated
// build configuration.
func (a *App) restartSwiftLSP() {
	idx := a.swiftServerIndex()
	if idx < 0 || a.root == "" {
		return
	}
	if old := a.customLSPs[idx]; old != nil {
		old.Stop()
	}
	a.invalidateHover()
	if covers := a.customCovers[idx]; covers != nil {
		for _, d := range a.docs {
			if !covers(d.path) {
				continue
			}
			d.diagnostics = nil
			for _, g := range a.groups() {
				if st := g.eds[d.path]; st != nil && d.buf != nil {
					st.SetDiagnostics(d.buf.Version(), nil)
				}
			}
		}
	}
	spec := a.customLSPSpecs[idx]
	gen, epoch := a.gen, a.serverEpoch
	name := spec.Name
	folders := lspWorkspaceFolders(a.workspaceFolders)
	a.customStates[idx] = struct {
		state langserver.State
		err   error
	}{}
	var m *langserver.Server
	m = languages.NewConfiguredServer(spec, a.root, folders, func(s langserver.State, err error) {
		a.post.Post(func() {
			if a.gen == gen && a.serverEpoch == epoch && a.customLSPs[idx] == m {
				a.customStates[idx] = struct {
					state langserver.State
					err   error
				}{s, err}
				a.serverStateLog(name, s, err)
			}
		})
	}, a.diagnosticsHandler(gen), a.serverLog(name))
	a.customLSPs[idx] = m
	a.wireApplyEdit(m)
	a.openServerDocuments(m)
}
