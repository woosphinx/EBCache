// Package cache implements EBCache's sliding media window on top of fixed
// size blocks. A Window belongs to exactly one prefetch generation: when the
// player seeks outside the window, the old Window is closed and a new one is
// created so late writers from the old generation can never pollute the new
// window.
//
// Two storage modes are supported:
//   - memory: every block lives in a right-sized Go byte slice;
//   - hybrid: fixed-size private temp file with sequential slot assignment
//     plus a bounded in-memory hot cache for the newest blocks.
package cache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var (
	ErrClosed        = errors.New("cache window closed")
	ErrEvicted       = errors.New("cache range no longer retained")
	ErrWindowFull    = errors.New("cache window capacity reached")
	ErrNotSequential = errors.New("cache write is not sequential")
	ErrBadOffset     = errors.New("cache offset outside media")
)

// Options configures one cache window.
type Options struct {
	Mode      string // "memory" or "hybrid"
	Capacity  int64  // maximum retained bytes in this window
	BlockSize int64  // fixed block size in bytes
	HotBytes  int64  // hybrid in-memory hot cache budget
	TempDir   string // hybrid private temp dir
	Name      string // short label used in temp file name
}

type block struct {
	idx    int64
	start  int64
	length int
	avail  int
	data   []byte // memory mode: always set; hybrid: set while hot
	slot   int64  // hybrid slot index
	pins   int
}

// Window is a concurrent sliding cache for one media generation.
type Window struct {
	mu         sync.Mutex
	ioMu       sync.RWMutex // guards backing file lifetime across reads/writes
	opts       Options
	base       int64
	total      int64
	blockSize  int64
	capacity   int64
	blocks     map[int64]*block
	firstIdx   int64
	writtenEnd int64
	used       int64
	closed     bool
	waitCh     chan struct{}

	file      *os.File
	filePath  string
	slotCount int64
	hotBlocks int64
	fileSize  int64
}

var safeLabel = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// NewWindow creates a window covering [start, total). start must be a valid
// media offset. No full-media allocation is performed.
func NewWindow(opts Options, total, start int64) (*Window, error) {
	if total <= 0 {
		return nil, errors.New("cache: total must be positive")
	}
	if start < 0 || start >= total {
		return nil, fmt.Errorf("cache: start offset %d outside [0,%d)", start, total)
	}
	if opts.BlockSize < 64<<10 {
		return nil, errors.New("cache: block size too small")
	}
	if opts.Capacity <= 0 {
		return nil, errors.New("cache: capacity must be positive")
	}
	capacity := opts.Capacity
	if capacity > total {
		capacity = total
	}
	if capacity < opts.BlockSize {
		capacity = opts.BlockSize
	}
	w := &Window{
		opts:       opts,
		base:       start,
		total:      total,
		blockSize:  opts.BlockSize,
		capacity:   capacity,
		blocks:     make(map[int64]*block),
		writtenEnd: start,
		waitCh:     make(chan struct{}),
	}
	if strings.EqualFold(opts.Mode, "hybrid") {
		if opts.TempDir == "" {
			return nil, errors.New("cache: hybrid mode needs TempDir")
		}
		slotCount := (capacity + opts.BlockSize - 1) / opts.BlockSize
		if slotCount < 1 {
			slotCount = 1
		}
		label := safeLabel.ReplaceAllString(opts.Name, "_")
		if label == "" {
			label = "win"
		} else if len(label) > 24 {
			label = label[:24]
		}
		f, err := os.CreateTemp(opts.TempDir, "ebcache-"+label+"-*.dat")
		if err != nil {
			return nil, fmt.Errorf("cache: create temp file: %w", err)
		}
		fileSize := slotCount * opts.BlockSize
		if err := f.Truncate(fileSize); err != nil {
			name := f.Name()
			_ = f.Close()
			_ = os.Remove(name)
			return nil, fmt.Errorf("cache: size temp file: %w", err)
		}
		w.file = f
		w.filePath = f.Name()
		w.slotCount = slotCount
		w.fileSize = fileSize
		if opts.HotBytes > 0 {
			w.hotBlocks = opts.HotBytes / opts.BlockSize
		}
	}
	return w, nil
}

// CleanupTempDir removes stale cache files left by an earlier crash. It is
// called once at startup before any new window is created.
func CleanupTempDir(dir string) {
	if dir == "" {
		return
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "ebcache-*.dat"))
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

func (w *Window) notifyLocked() {
	close(w.waitCh)
	w.waitCh = make(chan struct{})
}

// Base returns the first offset covered by this window.
func (w *Window) Base() int64 { return w.base }

// Total returns the media entity size.
func (w *Window) Total() int64 { return w.total }

// ContiguousEnd returns the end of the contiguously written/cached data.
func (w *Window) ContiguousEnd() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writtenEnd
}

// UsedBytes returns bytes currently retained in memory/file blocks.
func (w *Window) UsedBytes() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.used
}

// CacheStart returns the earliest retained offset, or writtenEnd when the
// window currently holds no retained blocks.
func (w *Window) CacheStart() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cacheStartLocked()
}

func (w *Window) cacheStartLocked() int64 {
	if b := w.blocks[w.firstIdx]; b != nil {
		return b.start
	}
	return w.writtenEnd
}

// ensureBlockLocked allocates the block for idx (relative to base). It never
// reuses a slot of a live block; window capacity guarantees no collision.
func (w *Window) ensureBlockLocked(idx, start int64) (*block, error) {
	if b := w.blocks[idx]; b != nil {
		return b, nil
	}
	length := int(w.blockSize)
	if rem := w.total - start; rem < int64(length) {
		length = int(rem)
	}
	if length <= 0 {
		return nil, ErrBadOffset
	}
	b := &block{idx: idx, start: start, length: length, slot: -1}
	if w.file == nil {
		b.data = make([]byte, length)
	} else {
		if w.hotBlocks > 0 {
			b.data = make([]byte, length)
			// Drop hot memory for blocks that fell behind the hot window.
			drop := idx - w.hotBlocks
			if drop >= 0 {
				if old := w.blocks[drop]; old != nil && old.data != nil {
					old.data = nil
				}
			}
		}
		b.slot = idx % w.slotCount
		// A live block at idx-slotCount would occupy the same slot. Under the
		// configured capacity and prefetch gating this cannot happen; guard
		// anyway so data is never overwritten.
		if old := w.blocks[idx-w.slotCount]; old != nil && old.idx != idx {
			return nil, ErrWindowFull
		}
	}
	w.blocks[idx] = b
	return b, nil
}

// WriteAt appends p at off. Writes must be strictly sequential at the
// window's contiguous end; partial writes return the number accepted.
func (w *Window) WriteAt(p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	written := 0
	for len(p) > 0 {
		w.ioMu.RLock()
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return written, ErrClosed
		}
		if off != w.writtenEnd {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return written, ErrNotSequential
		}
		if off < w.base || off >= w.total {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return written, ErrBadOffset
		}
		if w.used+int64(len(p)) > w.capacity {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return written, ErrWindowFull
		}
		idx := (off - w.base) / w.blockSize
		bstart := w.base + idx*w.blockSize
		inBlock := int(off - bstart)
		b, err := w.ensureBlockLocked(idx, bstart)
		if err != nil {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return written, err
		}
		if inBlock < 0 || inBlock >= b.length {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return written, ErrBadOffset
		}
		n := len(p)
		if rem := b.length - inBlock; n > rem {
			n = rem
		}
		b.pins++
		hot := b.data
		f := w.file
		slotOff := b.slot*w.blockSize + int64(inBlock)
		useFile := f != nil
		w.mu.Unlock()

		var werr error
		if useFile {
			if hot != nil {
				copy(hot[inBlock:inBlock+n], p[:n])
			}
			_, werr = f.WriteAt(p[:n], slotOff)
		} else {
			copy(hot[inBlock:inBlock+n], p[:n])
		}

		w.mu.Lock()
		if werr == nil {
			if end := inBlock + n; end > b.avail {
				b.avail = end
			}
			w.used += int64(n)
			w.writtenEnd = off + int64(n)
			w.notifyLocked()
		}
		b.pins--
		w.mu.Unlock()
		w.ioMu.RUnlock()
		if werr != nil {
			return written, werr
		}
		written += n
		off += int64(n)
		p = p[n:]
	}
	return written, nil
}

// ReadAt returns currently available cached bytes at off, waiting for the
// prefetcher when off is at the written frontier or inside a partially filled
// block. It returns io.EOF only when off is at/after the media end.
func (w *Window) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return 0, ErrClosed
		}
		if off < w.base {
			w.mu.Unlock()
			return 0, ErrEvicted
		}
		if off >= w.total {
			w.mu.Unlock()
			return 0, io.EOF
		}
		idx := (off - w.base) / w.blockSize
		b := w.blocks[idx]
		if b == nil {
			if off >= w.writtenEnd {
				ch := w.waitCh
				w.mu.Unlock()
				select {
				case <-ctx.Done():
					return 0, ctx.Err()
				case <-ch:
					continue
				}
			}
			w.mu.Unlock()
			return 0, ErrEvicted
		}
		inBlock := int(off - b.start)
		if inBlock >= b.avail {
			if inBlock >= b.length {
				w.mu.Unlock()
				return 0, io.EOF
			}
			ch := w.waitCh
			w.mu.Unlock()
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-ch:
				continue
			}
		}
		w.mu.Unlock()

		// Pin and perform file I/O only while holding ioMu.RLock so Close can
		// never close or detach the backing file underneath an active read.
		w.ioMu.RLock()
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return 0, ErrClosed
		}
		b = w.blocks[idx]
		if b == nil {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			continue
		}
		inBlock = int(off - b.start)
		if inBlock >= b.avail {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			continue
		}
		nReq := b.avail - inBlock
		if nReq > len(p) {
			nReq = len(p)
		}
		b.pins++
		hot := b.data
		f := w.file
		slotOff := b.slot*w.blockSize + int64(inBlock)
		w.mu.Unlock()

		var n int
		var err error
		if hot != nil {
			n = copy(p[:nReq], hot[inBlock:inBlock+nReq])
		} else if f != nil {
			n, err = f.ReadAt(p[:nReq], slotOff)
			if n > 0 && (err == nil || errors.Is(err, io.EOF)) {
				err = nil
			}
		} else {
			err = ErrClosed
		}

		w.mu.Lock()
		b.pins--
		if b.pins == 0 {
			// Wake EvictBefore retries / writers waiting on pinned blocks.
			w.notifyLocked()
		}
		w.mu.Unlock()
		w.ioMu.RUnlock()
		if n > 0 {
			return n, nil
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
}

// TryReadAt returns already-available cached bytes without waiting for the
// prefetcher. ok=false means the requested bytes are not currently cached.
// It is used by degraded sessions that serve what remains in cache and then
// stop instead of blocking on a prefetcher that is no longer running.
func (w *Window) TryReadAt(p []byte, off int64) (n int, ok bool, err error) {
	if len(p) == 0 {
		return 0, true, nil
	}
	for {
		w.ioMu.RLock()
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return 0, false, ErrClosed
		}
		if off < w.base {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return 0, false, ErrEvicted
		}
		if off >= w.total {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return 0, false, io.EOF
		}
		idx := (off - w.base) / w.blockSize
		b := w.blocks[idx]
		if b == nil || int(off-b.start) >= b.avail {
			w.mu.Unlock()
			w.ioMu.RUnlock()
			return 0, false, nil
		}
		inBlock := int(off - b.start)
		nReq := b.avail - inBlock
		if nReq > len(p) {
			nReq = len(p)
		}
		b.pins++
		hot := b.data
		f := w.file
		slotOff := b.slot*w.blockSize + int64(inBlock)
		w.mu.Unlock()

		var rerr error
		if hot != nil {
			n = copy(p[:nReq], hot[inBlock:inBlock+nReq])
		} else if f != nil {
			n, rerr = f.ReadAt(p[:nReq], slotOff)
			if n > 0 && (rerr == nil || errors.Is(rerr, io.EOF)) {
				rerr = nil
			}
		} else {
			rerr = ErrClosed
		}
		w.mu.Lock()
		b.pins--
		if b.pins == 0 {
			w.notifyLocked()
		}
		w.mu.Unlock()
		w.ioMu.RUnlock()
		if n > 0 {
			return n, true, nil
		}
		if rerr != nil {
			return 0, false, rerr
		}
		return 0, false, nil
	}
}

// EvictBefore drops complete blocks ending at or before off. It never drops a
// block that a reader currently pins; such blocks are retried next time.
func (w *Window) EvictBefore(off int64) int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0
	}
	var discarded int64
	for {
		b := w.blocks[w.firstIdx]
		if b == nil {
			break
		}
		if b.start+int64(b.length) > off {
			break
		}
		if b.pins > 0 {
			break
		}
		discarded += int64(b.avail)
		w.used -= int64(b.avail)
		delete(w.blocks, b.idx)
		w.firstIdx++
	}
	return discarded
}

// Close releases all retained data, wakes all waiters, and removes the
// backing temp file in hybrid mode. It returns bytes discarded from the
// window's retained total.
func (w *Window) Close() int64 {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return 0
	}
	// Mark closed and wake waiters first; in-flight disk I/O is allowed to
	// finish and is waited for below via ioMu before the file is detached.
	w.closed = true
	w.notifyLocked()
	w.mu.Unlock()

	w.ioMu.Lock()
	w.mu.Lock()
	discarded := w.used
	w.used = 0
	w.blocks = make(map[int64]*block)
	f := w.file
	name := w.filePath
	w.file = nil
	w.notifyLocked()
	w.mu.Unlock()

	if f != nil {
		_ = f.Close()
	}
	if name != "" {
		_ = os.Remove(name)
	}
	w.ioMu.Unlock()
	return discarded
}

// FileSize reports the allocated (fixed) temp file size, for tests/diagnostics.
func (w *Window) FileSize() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fileSize
}

// WindowStats separates quantities that are easy to confuse:
//   - Capacity: logical capacity reserved for this window (global pool budget);
//   - Used: valid bytes currently retained in live blocks (memory or file backed);
//   - Hot: bytes held in the in-memory hot cache (hybrid mode only);
//   - LogicalFileSize: fixed logical size of the backing temp file;
//   - Blocks: number of live blocks.
type WindowStats struct {
	Capacity        int64
	Used            int64
	Hot             int64
	LogicalFileSize int64
	Blocks          int
}

// Stats returns a consistent snapshot of the window's memory/file accounting.
func (w *Window) Stats() WindowStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	st := WindowStats{
		Capacity:        w.capacity,
		Used:            w.used,
		LogicalFileSize: w.fileSize,
		Blocks:          len(w.blocks),
	}
	for _, b := range w.blocks {
		if b != nil && b.data != nil {
			st.Hot += int64(len(b.data))
		}
	}
	return st
}

// WindowFileSize estimates the fixed logical temp-file size NewWindow will
// allocate for the given capacity, media total and block size. It mirrors the
// clamping rules of NewWindow so callers can check a global temp-file budget
// before creating the file.
func WindowFileSize(capacity, total, blockSize int64) int64 {
	if capacity <= 0 || total <= 0 || blockSize <= 0 {
		return 0
	}
	c := capacity
	if c > total {
		c = total
	}
	if c < blockSize {
		c = blockSize
	}
	slots := (c + blockSize - 1) / blockSize
	if slots < 1 {
		slots = 1
	}
	return slots * blockSize
}

// TempDirUsage sums the logical sizes of this program's cache files
// ("ebcache-*.dat") in dir. Only the dedicated cache directory is inspected;
// unrelated files are never counted or touched. Residual files that could not
// be deleted remain part of the usage and therefore count against the budget.
func TempDirUsage(dir string) int64 {
	if dir == "" {
		return 0
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "ebcache-*.dat"))
	var total int64
	for _, m := range matches {
		if fi, err := os.Stat(m); err == nil && fi.Mode().IsRegular() {
			total += fi.Size()
		}
	}
	return total
}
