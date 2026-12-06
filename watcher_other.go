//go:build !(darwin || dragonfly || freebsd || netbsd || openbsd)

package fswatch

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/sagernet/sing/common"
	E "github.com/sagernet/sing/common/exceptions"

	"github.com/fsnotify/fsnotify"
)

type backend struct {
	watcher *Watcher
	notify  *fsnotify.Watcher
	roots   []string
}

func newBackend(watcher *Watcher) (*backend, error) {
	notify, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, E.Cause(err, "fswatch: create fsnotify watcher")
	}
	b := &backend{
		watcher: watcher,
		notify:  notify,
	}
	err = b.watch()
	if err != nil {
		notify.Close()
		return nil, err
	}
	go b.loop()
	return b, nil
}

func (b *backend) watch() error {
	if b.watcher.watchDirect {
		b.roots = b.watcher.watchPath
	} else {
		b.roots = common.Uniq(common.Map(b.watcher.watchPath, filepath.Dir))
	}
	for _, root := range b.roots {
		err := b.notify.Add(root)
		if err != nil {
			return E.Cause(err, "fswatch: watch ", root)
		}
	}
	if b.watcher.watchDirect {
		return nil
	}
	for _, path := range b.watcher.watchPath {
		err := b.watchDirectory(path)
		if err != nil {
			return E.Cause(err, "fswatch: watch ", path)
		}
	}
	return nil
}

func (b *backend) watchDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return nil
	}
	return b.notify.Add(path)
}

func (b *backend) Close() error {
	return b.notify.Close()
}

func (b *backend) loop() {
	for {
		select {
		case event, loaded := <-b.notify.Events:
			if !loaded {
				return
			}
			b.handleEvent(event)
		case err, loaded := <-b.notify.Errors:
			if !loaded {
				return
			}
			b.watcher.logger.Error("fswatch: ", err)
		}
	}
}

func (b *backend) handleEvent(event fsnotify.Event) {
	if slices.Contains(b.roots, event.Name) && event.Has(fsnotify.Rename|fsnotify.Remove) {
		b.watcher.logger.Error("fswatch: watcher removed: ", event.Name)
	} else if slices.Contains(b.watcher.watchPath, event.Name) && event.Has(fsnotify.Create|fsnotify.Write) {
		if event.Has(fsnotify.Create) && !b.watcher.watchDirect {
			name := event.Name
			go func() {
				err := b.watchDirectory(name)
				if err != nil && !b.watcher.isClosed() {
					b.watcher.logger.Error(E.Cause(err, "fswatch: watch ", name))
				}
			}()
		}
		b.watcher.scheduleCallback(event.Name)
	}
	directory := filepath.Dir(event.Name)
	if slices.Contains(b.watcher.watchPath, directory) && event.Has(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) {
		b.watcher.scheduleCallback(directory)
	}
}
