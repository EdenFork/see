package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"see/locales"
)

func treeItemBounds(t *testing.T, h *harness, name string) ui.Rect {
	t.Helper()
	for _, access := range h.tt.AccessAll() {
		if access.Role == ui.RoleTreeItem && access.Name == name {
			return access.Bounds
		}
	}
	t.Fatalf("tree item %q not found in %v", name, h.tt.AccessAll())
	return ui.Rect{}
}

func treeRectCenter(r ui.Rect) ui.Point {
	return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

func dragBetween(h *harness, from, to ui.Point) {
	h.tt.Press(from, 0)
	mid := ui.Point{X: (from.X + to.X) / 2, Y: (from.Y + to.Y) / 2}
	h.tt.MoveTo(mid)
	h.tt.MoveTo(to)
	h.tt.Release(to)
	h.tt.Advance(time.Millisecond)
	h.tt.Frame()
}

func drainQueue(h *harness) {
	h.tt.Advance(time.Millisecond)
	for {
		select {
		case fn := <-h.q:
			fn()
			h.ran++
		default:
			h.tt.Frame()
			return
		}
	}
}

func TestTreeDragFolderOntoFileRowOrBlankSpaceDoesNotCopyToRoot(t *testing.T) {
	root := writeTree(t, map[string]string{
		"pkg/sub/file.go": "package sub\n",
		"notes.txt":       "hello\n",
	})
	h := newHarness(t, root)
	pkg := filepath.Join(root, "pkg")
	sub := filepath.Join(pkg, "sub")
	h.a.treeOpen.Add(pkg)
	h.settle(func() bool { return h.a.dirs[pkg] != nil && h.a.dirs[pkg].loaded })
	h.tt.Frame()

	subRect := treeItemBounds(t, h, "sub")
	pkgRect := treeItemBounds(t, h, "pkg")
	notesRect := treeItemBounds(t, h, "notes.txt")

	// Dropping onto a file row must not bubble into a root copy/move.
	dragBetween(h, treeRectCenter(subRect), treeRectCenter(notesRect))
	drainQueue(h)
	if h.a.deleteConfirm.Get() != nil {
		t.Fatalf("dropping a folder onto a file row opened a confirmation: %+v", h.a.deleteConfirm.Get())
	}
	if _, err := os.Stat(filepath.Join(root, "sub")); !os.IsNotExist(err) {
		t.Fatalf("dropping a folder onto a file row unexpectedly created root/sub")
	}

	// Dropping onto empty space below the tree must not copy into root either.
	blank := ui.Point{X: notesRect.X + notesRect.W/2, Y: notesRect.Y + 180}
	dragBetween(h, treeRectCenter(subRect), blank)
	drainQueue(h)
	if h.a.deleteConfirm.Get() != nil {
		t.Fatalf("dropping a folder onto blank space opened a confirmation: %+v", h.a.deleteConfirm.Get())
	}
	if _, err := os.Stat(filepath.Join(root, "sub")); !os.IsNotExist(err) {
		t.Fatalf("dropping a folder onto blank space unexpectedly created root/sub")
	}

	// Dropping onto its own parent folder is a no-op.
	dragBetween(h, treeRectCenter(subRect), treeRectCenter(pkgRect))
	drainQueue(h)
	if h.a.deleteConfirm.Get() != nil {
		t.Fatalf("dropping a folder onto its own parent opened a confirmation: %+v", h.a.deleteConfirm.Get())
	}

	// Dropping a folder onto its own descendant is a no-op.
	dragBetween(h, treeRectCenter(pkgRect), treeRectCenter(subRect))
	drainQueue(h)
	if h.a.deleteConfirm.Get() != nil {
		t.Fatalf("dropping a folder onto its descendant opened a confirmation: %+v", h.a.deleteConfirm.Get())
	}
	if _, err := os.Stat(filepath.Join(sub, "file.go")); err != nil {
		t.Fatalf("original folder was disturbed: %v", err)
	}
}

func TestTreeDragFolderOntoSiblingFolderConfirmsAndMoves(t *testing.T) {
	root := writeTree(t, map[string]string{
		"alpha/hello.go": "package alpha\n",
		"beta/keep.go":   "package beta\n",
	})
	h := newHarness(t, root)
	h.open("alpha/hello.go")
	h.tt.Frame()

	alphaRect := treeItemBounds(t, h, "alpha")
	betaRect := treeItemBounds(t, h, "beta")

	// Dragging alpha onto beta asks before moving; canceling leaves disk untouched.
	dragBetween(h, treeRectCenter(alphaRect), treeRectCenter(betaRect))
	h.settle(func() bool { return h.a.deleteConfirm.Get() != nil })
	q := h.a.deleteConfirm.Get()
	if want := locales.MoveIntoQuestion("alpha", "beta"); q.message != want {
		t.Fatalf("confirm message = %q, want %q", q.message, want)
	}
	if _, err := os.Stat(filepath.Join(root, "beta", "alpha")); !os.IsNotExist(err) {
		t.Fatalf("folder moved before user confirmed")
	}
	if err := h.tt.Click(locales.Cancel()); err != nil {
		t.Fatalf("click Cancel: %v", err)
	}
	h.tt.Frame()
	if h.a.deleteConfirm.Get() != nil {
		t.Fatalf("Cancel did not dismiss confirmation")
	}
	if _, err := os.Stat(filepath.Join(root, "alpha", "hello.go")); err != nil {
		t.Fatalf("Cancel disturbed source folder: %v", err)
	}

	// Dragging again and confirming moves alpha into beta and updates open tabs.
	dragBetween(h, treeRectCenter(alphaRect), treeRectCenter(betaRect))
	h.settle(func() bool { return h.a.deleteConfirm.Get() != nil })
	if err := h.tt.Click(locales.Move()); err != nil {
		t.Fatalf("click Move: %v", err)
	}
	movedFile := filepath.Join(root, "beta", "alpha", "hello.go")
	h.settle(func() bool {
		_, err := os.Stat(movedFile)
		return err == nil && h.a.docs[movedFile] != nil
	})
	if _, err := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Fatalf("source folder still exists after move")
	}
	if h.a.docs[filepath.Join(root, "alpha", "hello.go")] != nil {
		t.Fatalf("stale document entry remained after move")
	}
	if !h.a.focus.has(movedFile) {
		t.Fatalf("open tab was not updated to %q: order=%v", movedFile, h.a.focus.order)
	}
}

func TestTreeDragFolderWithAltConfirmsAndCopies(t *testing.T) {
	root := writeTree(t, map[string]string{
		"alpha/hello.go": "package alpha\n",
		"beta/keep.go":   "package beta\n",
	})
	h := newHarness(t, root)
	h.tt.Frame()

	alphaRect := treeItemBounds(t, h, "alpha")
	betaRect := treeItemBounds(t, h, "beta")

	h.tt.HoldModifiers(ui.Alt)
	dragBetween(h, treeRectCenter(alphaRect), treeRectCenter(betaRect))
	h.tt.HoldModifiers(0)

	h.settle(func() bool { return h.a.deleteConfirm.Get() != nil })
	q := h.a.deleteConfirm.Get()
	if want := locales.CopyIntoQuestion("alpha", "beta"); q.message != want {
		t.Fatalf("Alt-drag confirm message = %q, want %q", q.message, want)
	}
	if err := h.tt.Click(locales.Copy()); err != nil {
		t.Fatalf("click Copy: %v", err)
	}
	copiedFile := filepath.Join(root, "beta", "alpha", "hello.go")
	h.settle(func() bool {
		_, err := os.Stat(copiedFile)
		return err == nil
	})
	if _, err := os.Stat(filepath.Join(root, "alpha", "hello.go")); err != nil {
		t.Fatalf("source folder missing after Alt-drag copy: %v", err)
	}
}

func TestTreeDragNestedFolderOntoRootHeadingMovesToRoot(t *testing.T) {
	root := writeTree(t, map[string]string{
		"pkg/sub/file.go": "package sub\n",
	})
	h := newHarness(t, root)
	pkg := filepath.Join(root, "pkg")
	h.a.treeOpen.Add(pkg)
	h.settle(func() bool { return h.a.dirs[pkg] != nil && h.a.dirs[pkg].loaded })
	h.tt.Frame()

	subRect := treeItemBounds(t, h, "sub")
	pkgRect := treeItemBounds(t, h, "pkg")
	rootName := filepath.Base(root)
	var headingPoint ui.Point
	foundHeading := false
	for _, access := range h.tt.AccessAll() {
		if access.Name == commandLabel("file.new") {
			headingPoint = ui.Point{X: pkgRect.X + 24, Y: access.Bounds.Y + access.Bounds.H/2}
			foundHeading = true
			break
		}
	}
	if !foundHeading {
		t.Fatalf("tree heading controls not found in %v", h.tt.AccessAll())
	}

	// A top-level folder is already in root: dropping onto root heading is a no-op.
	dragBetween(h, treeRectCenter(pkgRect), headingPoint)
	drainQueue(h)
	if h.a.deleteConfirm.Get() != nil {
		t.Fatalf("dropping top-level folder onto root heading opened a confirmation: %+v", h.a.deleteConfirm.Get())
	}

	// Dropping a nested folder onto the root heading asks to move it to root.
	dragBetween(h, treeRectCenter(subRect), headingPoint)
	if h.a.deleteConfirm.Get() == nil {
		t.Fatalf("dropping nested folder onto root heading did not open a confirmation (heading=%v, pkg=%v, sub=%v)", headingPoint, pkgRect, subRect)
	}
	if want := locales.MoveIntoQuestion("sub", rootName); h.a.deleteConfirm.Get().message != want {
		t.Fatalf("confirm message = %q, want %q", h.a.deleteConfirm.Get().message, want)
	}
	if err := h.tt.Click(locales.Move()); err != nil {
		t.Fatalf("click Move: %v", err)
	}
	movedFile := filepath.Join(root, "sub", "file.go")
	h.settle(func() bool {
		_, err := os.Stat(movedFile)
		return err == nil
	})
	if _, err := os.Stat(filepath.Join(pkg, "sub")); !os.IsNotExist(err) {
		t.Fatalf("source nested folder still exists after move to root")
	}
}

func TestTreeDragMultiRootProtectsWorkspaceRootAndMovesAcrossRoots(t *testing.T) {
	base := t.TempDir()
	rootA := filepath.Join(base, "repo-a")
	rootB := filepath.Join(base, "repo-b")
	if err := os.MkdirAll(filepath.Join(rootA, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootA, "sub", "a.go"), []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rootB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "b.go"), []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := newMultiRootHarness(t, rootA)
	h.a.addWorkspaceFolder(rootB)
	h.settle(func() bool {
		return h.a.dirs[rootA] != nil && h.a.dirs[rootA].loaded &&
			h.a.dirs[rootB] != nil && h.a.dirs[rootB].loaded
	})
	h.tt.Frame()

	rootARect := treeItemBounds(t, h, "repo-a")
	rootBRect := treeItemBounds(t, h, "repo-b")
	subRect := treeItemBounds(t, h, "sub")

	// Workspace roots themselves cannot be dragged into another folder.
	dragBetween(h, treeRectCenter(rootARect), treeRectCenter(rootBRect))
	drainQueue(h)
	if h.a.deleteConfirm.Get() != nil {
		t.Fatalf("dragging a workspace root opened a confirmation: %+v", h.a.deleteConfirm.Get())
	}
	if _, err := os.Stat(filepath.Join(rootB, "repo-a")); !os.IsNotExist(err) {
		t.Fatalf("workspace root was copied/moved into another root")
	}

	// Dragging a subfolder onto another workspace root confirms and moves it.
	dragBetween(h, treeRectCenter(subRect), treeRectCenter(rootBRect))
	h.settle(func() bool { return h.a.deleteConfirm.Get() != nil })
	if want := locales.MoveIntoQuestion("sub", "repo-b"); h.a.deleteConfirm.Get().message != want {
		t.Fatalf("confirm message = %q, want %q", h.a.deleteConfirm.Get().message, want)
	}
	if err := h.tt.Click(locales.Move()); err != nil {
		t.Fatalf("click Move: %v", err)
	}
	movedFile := filepath.Join(rootB, "sub", "a.go")
	h.settle(func() bool {
		_, err := os.Stat(movedFile)
		return err == nil
	})
	if _, err := os.Stat(filepath.Join(rootA, "sub")); !os.IsNotExist(err) {
		t.Fatalf("source folder remained in repo-a after cross-root move")
	}
}

func TestTreeDragFileToEditorStillOpens(t *testing.T) {
	root := writeTree(t, map[string]string{
		"a.go": "package a\n",
		"b.go": "package b\n",
	})
	h := newHarness(t, root)
	h.open("a.go")
	h.tt.Frame()

	bRect := treeItemBounds(t, h, "b.go")
	// Drop inside the editor area on the right side of the window.
	editorPoint := ui.Point{X: harnessWidth - 200, Y: harnessHeight / 2}
	dragBetween(h, treeRectCenter(bRect), editorPoint)
	target := filepath.Join(root, "b.go")
	h.settle(func() bool { return h.a.focus.has(target) })
	if !strings.HasSuffix(h.a.focus.active, "b.go") {
		t.Fatalf("dragging file to editor did not open b.go: active=%q", h.a.focus.active)
	}
	if h.a.deleteConfirm.Get() != nil {
		t.Fatalf("dragging file to editor opened a confirmation: %+v", h.a.deleteConfirm.Get())
	}
}
