//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package fswatch

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	E "github.com/sagernet/sing/common/exceptions"

	"golang.org/x/sys/unix"
)

const (
	directoryNotes = unix.NOTE_WRITE | unix.NOTE_DELETE | unix.NOTE_RENAME
	fileNotes      = unix.NOTE_WRITE | unix.NOTE_EXTEND | unix.NOTE_ATTRIB | unix.NOTE_DELETE | unix.NOTE_RENAME
	removeNotes    = unix.NOTE_DELETE | unix.NOTE_RENAME
)

type backend struct {
	watcher *Watcher
	kqueue  int
	done    chan struct{}
	files   map[int]*watchFile
	targets []*watchTarget

	access sync.Mutex
	closed bool
}

type watchFile struct {
	file    *os.File
	target  *watchTarget
	size    int64
	modTime time.Time
	closed  bool
}

type watchTarget struct {
	path   string
	parent *watchFile
	file   *watchFile
}

type watchEvent struct {
	file  *watchFile
	notes uint32
}

func newBackend(watcher *Watcher) (*backend, error) {
	kqueue, err := unix.Kqueue()
	if err != nil {
		return nil, E.Cause(os.NewSyscallError("kqueue", err), "fswatch: create kqueue")
	}
	unix.CloseOnExec(kqueue)
	b := &backend{
		watcher: watcher,
		kqueue:  kqueue,
		done:    make(chan struct{}),
		files:   make(map[int]*watchFile),
	}
	err = b.watch()
	if err != nil {
		b.release()
		return nil, err
	}
	go b.loop()
	return b, nil
}

func (b *backend) watch() error {
	parents := make(map[string]*watchFile)
	for _, path := range b.watcher.watchPath {
		target := &watchTarget{path: path}
		b.targets = append(b.targets, target)
		if !b.watcher.watchDirect {
			parentPath := filepath.Dir(path)
			parent, loaded := parents[parentPath]
			if !loaded {
				var err error
				parent, err = b.open(parentPath, nil)
				if err != nil {
					return E.Cause(err, "fswatch: watch ", parentPath)
				}
				parents[parentPath] = parent
			}
			target.parent = parent
		}
		_, err := b.syncTarget(target)
		if err != nil && (b.watcher.watchDirect || !os.IsNotExist(err)) {
			return E.Cause(err, "fswatch: watch ", path)
		}
	}
	return nil
}

func (b *backend) Close() error {
	b.access.Lock()
	if b.closed {
		b.access.Unlock()
		<-b.done
		return nil
	}
	b.closed = true
	var changes [1]unix.Kevent_t
	unix.SetKevent(&changes[0], 0, unix.EVFILT_TIMER, unix.EV_ADD|unix.EV_ONESHOT)
	changes[0].Data = 1
	_, err := unix.Kevent(b.kqueue, changes[:], nil, nil)
	b.access.Unlock()
	if err != nil {
		return E.Cause(os.NewSyscallError("kevent", err), "fswatch: stop kqueue")
	}
	<-b.done
	return nil
}

func (b *backend) release() {
	for _, file := range b.files {
		file.file.Close()
	}
	b.files = nil
	unix.Close(b.kqueue)
}

func (b *backend) loop() {
	defer close(b.done)
	var (
		events  [16]unix.Kevent_t
		pending []watchEvent
	)
	for {
		n, err := unix.Kevent(b.kqueue, nil, events[:], nil)
		if err == unix.EINTR {
			continue
		} else if err != nil {
			b.watcher.logger.Error(E.Cause(os.NewSyscallError("kevent", err), "fswatch: read events"))
			b.access.Lock()
			b.closed = true
			b.access.Unlock()
			b.release()
			return
		}
		pending = pending[:0]
		var stopped bool
		for _, event := range events[:n] {
			if event.Filter == unix.EVFILT_TIMER {
				stopped = true
				continue
			}
			file := b.files[int(event.Ident)]
			if file == nil {
				continue
			}
			index := slices.IndexFunc(pending, func(it watchEvent) bool {
				return it.file == file
			})
			if index == -1 {
				pending = append(pending, watchEvent{file, event.Fflags})
			} else {
				pending[index].notes |= event.Fflags
			}
		}
		if stopped {
			b.release()
			return
		}
		for _, event := range pending {
			if !event.file.closed {
				b.handleEvent(event.file, event.notes)
			}
		}
	}
}

func (b *backend) handleEvent(file *watchFile, notes uint32) {
	target := file.target
	if target == nil {
		if notes&removeNotes != 0 {
			b.watcher.logger.Error("fswatch: watcher removed: ", file.file.Name())
			b.closeFile(file)
			return
		}
		for _, target = range b.targets {
			if target.parent == file {
				b.updateTarget(target)
			}
		}
		return
	}
	if notes&removeNotes != 0 {
		b.updateTarget(target)
		return
	}
	info, err := file.file.Stat()
	if err != nil {
		b.watcher.logger.Error(E.Cause(err, "fswatch: stat ", target.path))
		return
	}
	modified := info.Size() != file.size || !info.ModTime().Equal(file.modTime)
	file.size = info.Size()
	file.modTime = info.ModTime()
	if modified || notes&(unix.NOTE_WRITE|unix.NOTE_EXTEND) != 0 {
		b.watcher.scheduleCallback(target.path)
	}
}

func (b *backend) updateTarget(target *watchTarget) {
	updated, err := b.syncTarget(target)
	if err != nil {
		if !os.IsNotExist(err) {
			b.watcher.logger.Error(E.Cause(err, "fswatch: watch ", target.path))
		} else if b.watcher.watchDirect {
			b.watcher.logger.Error("fswatch: watcher removed: ", target.path)
		}
	}
	if updated {
		b.watcher.scheduleCallback(target.path)
	}
}

func (b *backend) syncTarget(target *watchTarget) (bool, error) {
	info, err := os.Stat(target.path)
	if err != nil {
		if target.file != nil {
			b.closeFile(target.file)
			target.file = nil
		}
		return false, err
	}
	if target.file != nil {
		fileInfo, err := target.file.file.Stat()
		if err == nil && os.SameFile(fileInfo, info) {
			return false, nil
		}
		b.closeFile(target.file)
		target.file = nil
	}
	file, err := b.open(target.path, target)
	if err != nil {
		return false, err
	}
	target.file = file
	return true, nil
}

func (b *backend) open(path string, target *watchTarget) (*watchFile, error) {
	file, err := os.OpenFile(path, openFlags, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	notes := uint32(fileNotes)
	if info.IsDir() {
		notes = directoryNotes
	}
	var changes [1]unix.Kevent_t
	unix.SetKevent(&changes[0], int(file.Fd()), unix.EVFILT_VNODE, unix.EV_ADD|unix.EV_CLEAR)
	changes[0].Fflags = notes
	_, err = unix.Kevent(b.kqueue, changes[:], nil, nil)
	if err != nil {
		file.Close()
		return nil, os.NewSyscallError("kevent", err)
	}
	watchFile := &watchFile{
		file:    file,
		target:  target,
		size:    info.Size(),
		modTime: info.ModTime(),
	}
	b.files[int(file.Fd())] = watchFile
	return watchFile, nil
}

func (b *backend) closeFile(file *watchFile) {
	file.closed = true
	delete(b.files, int(file.file.Fd()))
	file.file.Close()
}
