package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"see/locales"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"see/internal/workspace"
)

type entryPrompt struct {
	dir, name, err string
	folder         bool
}

func (a *App) requestTrash(path string) {
	if a.isWorkspaceFolder(path) || !a.withinWorkspace(path) || a.deleteConfirm.Get() != nil {
		return
	}
	var dirty []*doc
	for _, d := range a.dirtyDocs() {
		if workspace.Within(path, d.path) {
			dirty = append(dirty, d)
		}
	}
	if a.guardDirty(dirty, func() { a.requestTrash(path) }) {
		return
	}
	q := &confirmation{message: locales.TrashQuestion(filepath.Base(path))}
	q.actions = []action{
		{locales.MoveToTrash(), func() {
			if a.deleteConfirm.Get() != q {
				return
			}
			a.deleteConfirm.Set(nil)
			gen, trash, post := a.gen, a.host.TrashItem, a.post.Post
			a.safeGo("app/file_actions/requestTrash", func() {
				err := trash(path)
				post(func() {
					if a.gen != gen {
						return
					}
					if err != nil {
						a.fail(locales.MsgCouldNotMoveToTrash() + err.Error())
						return
					}
					a.removed(path)
					a.refreshDir(filepath.Dir(path))
					a.refreshGit()
					a.quick.files, a.quick.err = nil, nil
					a.filter.forQuery = ""
				})
			})
		}},
		{locales.Cancel(), func() {
			if a.deleteConfirm.Get() == q {
				a.deleteConfirm.Set(nil)
			}
		}},
	}
	a.deleteConfirm.Set(q)
}

func (a *App) entryTarget() string {
	if a.filter.selected != nil {
		p := a.filter.selected.Peek()
		if p != "" && !isPlaceholder(p) {
			if a.isTreeDir(p) {
				return p
			}
			return filepath.Dir(p)
		}
	}
	return a.root
}

func (a *App) beginEntry(dir string, folder bool) {
	a.filter.clearQuery()
	a.syncFilter()
	a.createEntry = &entryPrompt{dir: dir, folder: folder}
	a.filter.refreshView()
	if dir != a.root {
		a.revealInTree(dir)
		a.treeOpen.Add(dir)
	}
}

func (a *App) withEntryPrompt(dir string, entries []string) []string {
	if a.createEntry != nil && a.createEntry.dir == dir {
		at := 0
		if !a.createEntry.folder {
			for at < len(entries) && a.isTreeDir(entries[at]) {
				at++
			}
		}
		return slices.Insert(entries, at, dir+entrySuffix)
	}
	return entries
}

func (a *App) entryPanel() {
	q := a.createEntry
	title := "New File"
	if q.folder {
		title = "New Folder"
	}
	ui.Column().Style(s.Grow(1), s.Gap(3)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			if q.folder {
				folderGlyph(false, 16)
			} else {
				fileIcon(q.name, 16)
			}

			name := ui.NewSignal(q.name)
			field := ui.TextInput(name).OnChange(func() { q.name = name.Peek() }).OnSubmit(func() {
				a.submitEntry(q)
				a.filter.refreshView()
			}).Placeholder(locales.MsgPath()).Label(title+locales.MsgName()).Style(s.Grow(1), s.Height(20), s.Padding(0, 4), s.FontSize(12), s.TextColor(textColor)).AutoFocus()
			field.OnShortcut(0, ui.KeyEscape, func() {
				a.createEntry = nil
				a.filter.refreshView()
			})
		})
		if q.err != "" {
			ui.Text(q.err).Style(s.TextColor(errColor), s.FontSize(12))
		}
	})
}

func (a *App) submitEntry(q *entryPrompt) {
	if a.createEntry != q {
		return
	}
	name := strings.TrimSpace(q.name)
	// The name is user input relative to q.dir: normalize it through the
	// same confined join the other root-relative inputs use, so nothing
	// absolute, nothing with a leading .. and nothing NUL-bearing can
	// create outside the folder it was typed in.
	path, err := workspace.JoinRel(q.dir, name)
	if err != nil || path == q.dir {
		q.err = locales.MsgEnterARelativePathWithinThisFolder()
		return
	}
	gen, post := a.gen, a.post.Post
	a.createEntry = nil
	a.safeGo("app/file_actions/submitEntry", func() {
		var err error
		err = os.MkdirAll(filepath.Dir(path), 0755)
		if err == nil && q.folder {
			err = os.Mkdir(path, 0755)
		} else if err == nil {
			var f *os.File
			f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
			if err == nil {
				err = f.Close()
			}
		}
		post(func() {
			if a.gen != gen {
				return
			}
			defer a.filter.refreshView()
			if err != nil {
				q.err = fmt.Sprintf(locales.MsgCouldNotCreateV(), err)
				if a.createEntry == nil {
					a.createEntry = q
				} else {
					a.fail(q.err)
				}
				return
			}
			a.refreshDir(q.dir)
			a.quick.files, a.quick.err = nil, nil
			a.filter.forQuery = ""
			a.treeOpen.Add(q.dir)
			a.revealInTree(path)
			if !q.folder {
				a.userOpen(path)
			}
		})
	})
}

func (a *App) openDropped(g *group, zone side, paths []string) {
	target := g
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			a.fail(locales.MsgCouldNotOpenDroppedFile() + path)
			continue
		}
		if zone != sideNone {
			target = a.splitBeside(g, zone)
			zone = sideNone
		}
		a.cancelNav()
		a.openIn(target, path, goTo{})
	}
}

func (a *App) canDropIntoTreeDir(v *tabDrag, dir string) bool {
	if v == nil || v.from != nil || v.change != nil || v.path == "" || dir == "" {
		return false
	}
	src := filepath.Clean(v.path)
	dir = filepath.Clean(dir)
	if a.isWorkspaceFolder(src) || !a.withinWorkspace(src) || !a.withinWorkspace(dir) {
		return false
	}
	if workspace.Within(src, dir) {
		return false
	}
	return filepath.Dir(src) != dir
}

func (a *App) requestTreeDrop(src, dir string, copyMode bool) {
	src = filepath.Clean(src)
	dir = filepath.Clean(dir)
	if !a.canDropIntoTreeDir(&tabDrag{path: src}, dir) || a.deleteConfirm.Get() != nil {
		return
	}
	targetName := filepath.Base(dir)
	if a.isWorkspaceFolder(dir) {
		targetName = a.workspaceFolderLabel(dir)
	}
	var message, confirmLabel string
	if copyMode {
		message = locales.CopyIntoQuestion(filepath.Base(src), targetName)
		confirmLabel = locales.Copy()
	} else {
		message = locales.MoveIntoQuestion(filepath.Base(src), targetName)
		confirmLabel = locales.Move()
	}
	q := &confirmation{
		message:        message,
		nonDestructive: true,
	}
	q.actions = []action{
		{confirmLabel, func() {
			if a.deleteConfirm.Get() != q {
				return
			}
			a.deleteConfirm.Set(nil)
			if copyMode {
				a.copyInto(dir, []string{src})
			} else {
				a.moveInto(dir, src)
			}
		}},
		{locales.Cancel(), func() {
			if a.deleteConfirm.Get() == q {
				a.deleteConfirm.Set(nil)
			}
		}},
	}
	a.deleteConfirm.Set(q)
}

func (a *App) moveInto(dir, src string) {
	src = filepath.Clean(src)
	dst := filepath.Join(filepath.Clean(dir), filepath.Base(src))
	if dst == src {
		return
	}
	gen, post := a.gen, a.post.Post
	a.safeGo("app/file_actions/moveInto", func() {
		err := moveEntry(src, dst)
		post(func() {
			if a.gen != gen {
				return
			}
			if err != nil {
				a.fail(locales.MsgCouldNotMove() + err.Error())
				return
			}
			a.renamed(src, dst)
		})
	})
}

func moveEntry(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		realSrc, err := filepath.EvalSymlinks(src)
		if err != nil {
			return err
		}
		realParent, err := filepath.EvalSymlinks(filepath.Dir(dst))
		if err != nil {
			return err
		}
		if workspace.Within(realSrc, realParent) {
			return fmt.Errorf("cannot move a folder into itself")
		}
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("an item with that name already exists")
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(src, dst)
}

func (a *App) copyInto(dir string, paths []string) {
	gen, post := a.gen, a.post.Post
	a.safeGo("app/file_actions/copyInto", func() {
		var failures []string
		for _, src := range paths {
			dst := filepath.Join(dir, filepath.Base(filepath.Clean(src)))
			if err := copyEntry(src, dst); err != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", filepath.Base(src), err))
			}
		}
		post(func() {
			if a.gen != gen {
				return
			}
			a.refreshDir(dir)
			a.quick.files, a.quick.err = nil, nil
			a.filter.forQuery = ""
			a.treeOpen.Add(dir)
			if len(failures) > 0 {
				a.fail(locales.MsgCouldNotCopy() + strings.Join(failures, "; "))
			}
		})
	})
}

func copyEntry(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		realSrc, err := filepath.EvalSymlinks(src)
		if err != nil {
			return err
		}
		realParent, err := filepath.EvalSymlinks(filepath.Dir(dst))
		if err != nil {
			return err
		}
		if workspace.Within(realSrc, realParent) {
			return fmt.Errorf("cannot copy a folder into itself")
		}
		if err = os.Mkdir(dst, info.Mode().Perm()); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err = copyEntry(filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("unsupported file type")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(dst)
	}
	return err
}

func (a *App) treeDropCopyMode() bool {
	if c := ui.Current(); c != nil {
		return c.Modifiers()&ui.Alt != 0
	}
	if a.ctx != nil {
		return a.ctx.Modifiers()&ui.Alt != 0
	}
	return false
}

func (a *App) attachTreeFolderDrop(row ui.Element, dir string) {
	nativeOver, localOver := ui.NewSignal(false), ui.NewSignal(false)
	row.OnFileDrop(func(paths []string) { a.copyInto(dir, paths) })
	row.OnDrop(func(v *tabDrag, _ ui.Point) {
		if a.canDropIntoTreeDir(v, dir) {
			copyMode := a.treeDropCopyMode()
			a.queueDropAction(func() {
				a.requestTreeDrop(v.path, dir, copyMode)
			})
		}
	})
	row.OnDragOver(func(v *tabDrag, over bool) {
		localOver.Set(over && a.canDropIntoTreeDir(v, dir))
	})
	row.OnFileDragOver(nativeOver.Set)
	row.Style(s.Dynamic(func() s.Attr {
		if nativeOver.Get() || localOver.Get() {
			return s.Background(colors().DropZone)
		}
		return s.Of()
	}))
}
