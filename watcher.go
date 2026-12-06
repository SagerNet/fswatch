package fswatch

import (
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/logger"
)

const DefaultWaitTimeout = 100 * time.Millisecond

// Watcher is a simple file watcher to watch updates correctly.
type Watcher struct {
	watchDirect bool
	watchPath   []string
	callback    func(path string)
	waitTimeout time.Duration
	logger      logger.Logger

	stateAccess sync.Mutex
	backend     *backend
	timerMap    map[string]pendingCallback
	closed      bool
}

type pendingCallback struct {
	generation uint64
	timer      *time.Timer
}

type Options struct {
	// Path is the list of files or directories to watch
	// It is the caller's responsibility to ensure that paths are absolute.
	// For a directory, the callback is called with the directory path when
	// directory entries are created, renamed or removed (and on non-kqueue
	// platforms, when child files are written in place).
	Path []string

	// Direct is the flag to watch the file directly if file will never be removed
	Direct bool

	// Callback is the function to call when a file is updated
	Callback func(path string)

	// WaitTimeout is the time to wait write events before calling the callback
	// DefaultWaitTimeout is used by default
	WaitTimeout time.Duration

	// Logger is the logger to log errors
	// optional
	Logger logger.Logger
}

func NewWatcher(options Options) (*Watcher, error) {
	if len(options.Path) == 0 || options.Callback == nil {
		return nil, os.ErrInvalid
	}
	waitTimeout := options.WaitTimeout
	if waitTimeout == 0 {
		waitTimeout = DefaultWaitTimeout
	}
	watchLogger := options.Logger
	if watchLogger == nil {
		watchLogger = logger.NOP()
	}
	return &Watcher{
		watchDirect: options.Direct,
		watchPath:   common.Uniq(common.Map(options.Path, filepath.Clean)),
		callback:    options.Callback,
		waitTimeout: waitTimeout,
		logger:      watchLogger,
		timerMap:    make(map[string]pendingCallback),
	}, nil
}

func (w *Watcher) Start() error {
	w.stateAccess.Lock()
	defer w.stateAccess.Unlock()
	if w.closed {
		return os.ErrClosed
	}
	backend, err := newBackend(w)
	if err != nil {
		return err
	}
	w.backend = backend
	return nil
}

func (w *Watcher) Close() error {
	w.stateAccess.Lock()
	if w.closed {
		w.stateAccess.Unlock()
		return nil
	}
	w.closed = true
	timers := make([]*time.Timer, 0, len(w.timerMap))
	for path, pending := range w.timerMap {
		timers = append(timers, pending.timer)
		delete(w.timerMap, path)
	}
	backend := w.backend
	w.backend = nil
	w.stateAccess.Unlock()

	for _, timer := range timers {
		timer.Stop()
	}
	if backend == nil {
		return nil
	}
	return backend.Close()
}

func (w *Watcher) isClosed() bool {
	w.stateAccess.Lock()
	defer w.stateAccess.Unlock()
	return w.closed
}

func (w *Watcher) scheduleCallback(path string) {
	w.stateAccess.Lock()
	if w.closed {
		w.stateAccess.Unlock()
		return
	}

	pending := w.timerMap[path]
	generation := pending.generation + 1
	if pending.timer != nil {
		pending.timer.Stop()
	}
	w.timerMap[path] = pendingCallback{
		generation: generation,
		timer:      time.AfterFunc(w.waitTimeout, func() { w.fireCallback(path, generation) }),
	}
	w.stateAccess.Unlock()
}

func (w *Watcher) fireCallback(path string, generation uint64) {
	w.stateAccess.Lock()
	if w.closed {
		w.stateAccess.Unlock()
		return
	}

	pending, loaded := w.timerMap[path]
	if !loaded || pending.generation != generation {
		w.stateAccess.Unlock()
		return
	}
	delete(w.timerMap, path)
	callback := w.callback
	w.stateAccess.Unlock()

	callback(path)
}
