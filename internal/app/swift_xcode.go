package app

import (
	"see/internal/langserver"
	"see/internal/languages"
)

func (a *App) customSwiftServerIndex() int {
	for i := range a.customLSPSpecs {
		if a.customCovers[i] != nil && a.customCovers[i]("file.swift") {
			return i
		}
	}
	return -1
}

func (a *App) swiftServerActive() bool {
	m := a.serverFor("file.swift")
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
	if a.root == "" {
		return
	}
	clearDiagnostics := func(covers func(string) bool) {
		a.invalidateHover()
		if covers == nil {
			return
		}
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
	gen, epoch := a.gen, a.serverEpoch
	folders := lspWorkspaceFolders(a.workspaceFolders)
	if idx := a.customSwiftServerIndex(); idx >= 0 {
		if old := a.customLSPs[idx]; old != nil {
			old.Stop()
		}
		clearDiagnostics(a.customCovers[idx])
		spec := a.customLSPSpecs[idx]
		name := spec.Name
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
		return
	}
	if a.swiftLSP == nil {
		return
	}
	a.swiftLSP.Stop()
	clearDiagnostics(func(path string) bool { return languages.SwiftLanguage(path) != "" })
	a.swiftState, a.swiftErr = langserver.Off, nil
	var m *langserver.Server
	m = languages.NewSwiftServer(a.root, folders, func(s langserver.State, err error) {
		a.post.Post(func() {
			if a.gen == gen && a.serverEpoch == epoch && a.swiftLSP == m {
				a.swiftState, a.swiftErr = s, err
				a.serverStateLog("sourcekit-lsp", s, err)
			}
		})
	}, a.diagnosticsHandler(gen), a.serverLog("sourcekit-lsp"))
	a.swiftLSP = m
	a.wireApplyEdit(m)
	a.openServerDocuments(m)
}
