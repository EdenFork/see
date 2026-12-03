package app

import (
	"path/filepath"
	"testing"

	"see/internal/cli"

	"github.com/egoist/mygo/ui/editor"
)

func TestCLIProjectGotoUsesLiveBufferUTF16Position(t *testing.T) {
	root := writeTree(t, map[string]string{"Assets/Scripts/Player.cs": "first\n中😀x\nlast"})
	file := filepath.Join(root, "Assets", "Scripts", "Player.cs")
	h := newHarness(t, "")
	req := cli.Request{Project: root, Path: file, Line: 2, Column: 4}
	h.a.openRequest(req)
	if h.a.root != root || h.a.activePath() != file {
		t.Fatalf("cold open: root=%q, file=%q", h.a.root, h.a.activePath())
	}
	h.settle(func() bool { return h.a.focus.eds[file] != nil })
	ed := h.a.focus.eds[file]
	if pos := ed.CursorPos(); pos != (editor.Pos{Line: 1, Col: len("中😀")}) {
		t.Fatalf("cold open cursor = %+v", pos)
	}
	d := h.a.docs[file]
	d.buf.Set("first\n😀あxy\nlast")
	for _, tc := range []struct {
		line, column int
		want         editor.Pos
	}{
		{2, 3, editor.Pos{Line: 1, Col: len("😀")}},
		{2, 2, editor.Pos{Line: 1, Col: 0}},
		{99, 99, editor.Pos{Line: 2, Col: len("last")}},
	} {
		req.Line, req.Column = tc.line, tc.column
		h.a.openRequest(req)
		if pos := ed.CursorPos(); pos != tc.want || h.a.docs[file] != d || len(h.a.focus.order) != 1 {
			t.Fatalf("handoff to %d:%d: cursor=%+v, tabs=%q", tc.line, tc.column, pos, h.a.focus.order)
		}
	}
}

func TestCLIProjectGotoOpensExternalFileUnderProject(t *testing.T) {
	root := t.TempDir()
	pkg := writeTree(t, map[string]string{"Package.cs": "x😀y"})
	file := filepath.Join(pkg, "Package.cs")
	h := newHarness(t, "")
	h.a.openRequest(cli.Request{Project: root, Path: file, Line: 1, Column: 4})
	if h.a.root != root || h.a.activePath() != file || h.a.withinWorkspace(file) || h.a.cfg.IsTrusted(pkg) || h.a.workspaceTrusted() {
		t.Fatalf("external jump: root=%q, file=%q, folders=%v", h.a.root, h.a.activePath(), h.a.workspaceFolders)
	}
	h.settle(func() bool { return h.a.focus.eds[file] != nil })
	if pos := h.a.focus.eds[file].CursorPos(); pos != (editor.Pos{Col: len("x😀")}) {
		t.Fatalf("external cursor = %+v", pos)
	}
}

func TestCLIProjectGotoSelectsRequestedWorkspace(t *testing.T) {
	root := writeTree(t, map[string]string{"Assets/Player.cs": "text"})
	file := filepath.Join(root, "Assets", "Player.cs")
	primary := &projectWindow{app: &App{}}
	standalone := &projectWindow{app: &App{docs: map[string]*doc{file: {path: file}}}}
	diff := &projectWindow{app: &App{layout: &layout{g: &group{order: []string{"diff"}}}}}
	other := &projectWindow{app: &App{root: root, workspaceID: root + ".code-workspace", docs: map[string]*doc{file: {path: file}}}}
	target := &projectWindow{app: &App{root: root, workspaceID: root}}
	closed := &projectWindow{app: target.app, win: &fakeProjectTabWindow{destroyed: true}}
	for _, tc := range []struct {
		name      string
		projects  []*projectWindow
		newWindow bool
		want      *projectWindow
	}{
		{"project over open file", []*projectWindow{primary, other, closed, target}, false, target},
		{"empty welcome", []*projectWindow{primary, other}, false, primary},
		{"preserve other project", []*projectWindow{other}, false, nil},
		{"preserve standalone file", []*projectWindow{standalone}, false, nil},
		{"preserve diff", []*projectWindow{diff}, false, nil},
		{"force new window", []*projectWindow{primary, target}, true, nil},
	} {
		req := cli.Request{Project: root, Path: file, Line: 1, Column: 1, NewWindow: tc.newWindow}
		if got := windowForRequest(tc.projects, req); got != tc.want {
			t.Errorf("%s: got window %p, want %p", tc.name, got, tc.want)
		}
	}
}

func TestCLIPathOpensFileOrFolder(t *testing.T) {
	root := writeTree(t, map[string]string{"main.go": "package main\n"})
	h := newHarness(t, "")
	h.a.openCLIPath(filepath.Join(root, "main.go"))
	if h.a.root != root || h.a.activePath() != filepath.Join(root, "main.go") {
		t.Fatalf("file: root=%q active=%q", h.a.root, h.a.activePath())
	}
	h.a.closeWorkspace()
	h.a.openCLIPath(root)
	if h.a.root != root {
		t.Fatalf("folder: root=%q", h.a.root)
	}
}
