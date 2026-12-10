package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ipfs/go-cid"

	"github.com/thegriglat/meshirc/internal/crypto"
	"github.com/thegriglat/meshirc/internal/model"
	"github.com/thegriglat/meshirc/internal/store"
)

const (
	progressEvery    = time.Second
	stallTimeout     = 2 * time.Minute
	autoFetchTimeout = 15 * time.Minute
	maxFileNameLen   = 200
)

// Share implements Backend: validates, then encrypts and publishes the file
// in the background (progress and result come as EvTransfer / EvError).
func (c *Client) Share(ctx context.Context, buffer, path string) error {
	if strings.HasPrefix(buffer, "@") {
		return errors.New("file sharing works only in channels")
	}
	ch := c.channel(buffer)
	if ch == nil {
		return fmt.Errorf("not in %s", buffer)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return fmt.Errorf("%s is not a regular file", path)
	}
	name := filepath.Base(path)
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if !c.bg.Go(func() {
		defer f.Close()
		c.shareFile(ch, f, abs, name, fi.Size())
	}) {
		f.Close()
		return ErrClosed
	}
	return nil
}

func (c *Client) shareFile(ch *channel, f io.Reader, path, name string, size int64) {
	x := Transfer{ID: xferSeq.Add(1), Upload: true, Name: name, Total: size}
	fail := func(err error) {
		c.xferFailed(ch.name, x, fmt.Sprintf("share %s: %v", name, err), err)
	}
	c.emitXfer(ch.name, x, fmt.Sprintf("sharing %s (%s)…", name, humanSize(size)))
	pr := c.newProgress(ch.name, x, "uploading", f)
	key := ch.current() // the file key of the newest epoch; FileRef.Epoch names it
	enc, err := crypto.NewEncryptReader(key.file, pr)
	if err != nil {
		fail(err)
		return
	}
	root, err := c.n.AddFile(ch.ctx, enc)
	if err != nil {
		if ch.ctx.Err() == nil {
			fail(err)
		}
		return
	}
	ref := &model.FileRef{CID: root.String(), Name: name, Size: size, Mime: mime.TypeByExtension(filepath.Ext(name)), Epoch: key.epoch}
	b := c.body(model.KindFile, "")
	b.File = ref
	if err := ch.send(ch.ctx, b); err != nil {
		fail(err)
		return
	}
	x.CID, x.State, x.Done, x.Path = ref.CID, XferDone, size, path
	c.emitXfer(ch.name, x, fmt.Sprintf("shared %s (%s) %s", name, humanSize(size), ref.CID))
}

// xferSeq numbers transfers (Transfer.ID).
var xferSeq atomic.Uint64

func (c *Client) emitXfer(buffer string, x Transfer, text string) {
	c.emit(Event{Type: EvTransfer, Buffer: buffer, Text: text, Xfer: &x})
}

// xferFailed reports a failed transfer as EvError (the line headless and
// plain UIs show) carrying the structured state.
func (c *Client) xferFailed(buffer string, x Transfer, text string, err error) {
	x.State, x.Err = XferFailed, err.Error()
	c.emit(Event{Type: EvError, Buffer: buffer, Text: text, Xfer: &x})
}

// Get implements Backend.
func (c *Client) Get(ctx context.Context, buffer, cidOrPrefix, dir string) error {
	if strings.HasPrefix(buffer, "@") {
		return errors.New("files are not supported in DMs")
	}
	ch := c.channel(buffer)
	if ch == nil {
		return fmt.Errorf("not in %s", buffer)
	}
	cidOrPrefix = strings.TrimSpace(cidOrPrefix)
	m, err := c.st.FindFile(ch.name, cidOrPrefix)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no file %q in %s", cidOrPrefix, ch.name)
	}
	if err != nil {
		return err
	}
	if m.File == nil {
		return fmt.Errorf("no file %q in %s", cidOrPrefix, ch.name)
	}
	root, err := cid.Decode(m.File.CID)
	if err != nil {
		return fmt.Errorf("bad file CID: %w", err)
	}
	if dir == "" {
		dir = c.opts.DownloadDir
	}
	if dir == "" {
		return errors.New("no download directory configured")
	}
	ref := *m.File
	if !c.bg.Go(func() { c.download(ch, ref, root, dir) }) {
		return ErrClosed
	}
	return nil
}

func (c *Client) download(ch *channel, ref model.FileRef, root cid.Cid, dir string) {
	name := sanitizeFileName(ref.Name)
	x := Transfer{ID: xferSeq.Add(1), CID: ref.CID, Name: name, Total: ref.Size}
	fail := func(err error) {
		if ch.ctx.Err() == nil {
			c.xferFailed(ch.name, x, fmt.Sprintf("download of %s failed: %v", name, err), err)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(err)
		return
	}
	c.emitXfer(ch.name, x, fmt.Sprintf("downloading %s (%s)…", name, humanSize(ref.Size)))

	ctx, cancel := context.WithCancelCause(ch.ctx)
	defer cancel(nil)
	watch := newStallWatch(ctx, cancel)
	r, err := c.n.GetFile(ctx, root)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			err = cause
		}
		fail(err)
		return
	}
	defer r.Close()
	dec, err := crypto.NewDecryptReaderKeys(ch.fileKeys(ref.Epoch), stallReader{r: r, w: watch})
	if err != nil {
		fail(err)
		return
	}
	tmp, err := os.CreateTemp(dir, ".meshirc-*.part")
	if err != nil {
		fail(err)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once linked/renamed away
	pr := c.newProgress(ch.name, x, "downloading", dec)
	n, err := io.Copy(tmp, pr)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			err = cause
		}
		fail(err)
		return
	}
	final, err := placeFile(tmpName, dir, name)
	if err != nil {
		fail(err)
		return
	}
	x.State, x.Done, x.Path = XferDone, n, final
	c.emitXfer(ch.name, x, fmt.Sprintf("saved %s (%s)", final, humanSize(n)))
}

// placeFile moves tmp to dir/name without overwriting anything: on a
// clash it tries "name (1).ext", "name (2).ext", …
func placeFile(tmp, dir, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" { // ".bashrc"
		stem, ext = name, ""
	}
	for i := 0; i < 10000; i++ {
		cand := name
		if i > 0 {
			cand = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		path := filepath.Join(dir, cand)
		err := os.Link(tmp, path)
		if err == nil {
			return path, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		// Hard links unsupported: fall back to check-then-rename.
		if _, serr := os.Lstat(path); errors.Is(serr, os.ErrNotExist) {
			if err := os.Rename(tmp, path); err != nil {
				return "", err
			}
			return path, nil
		}
	}
	return "", errors.New("too many files with the same name")
}

// sanitizeFileName turns a name received from the network into a safe
// single path component.
func sanitizeFileName(name string) string {
	name = strings.ToValidUTF8(name, "_")
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case unicode.IsControl(r), strings.ContainsRune(`<>:"|?*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	name = strings.TrimSpace(b.String())
	name = strings.TrimRight(name, ". ") // Windows dislikes trailing dots/spaces
	for len(name) > maxFileNameLen {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}

// autoFetch pulls the ciphertext of a small shared file into the local
// blockstore in the background.
func (c *Client) autoFetch(ch *channel, ref model.FileRef) {
	if c.opts.AutoFetchMax < 0 || ref.Size > c.opts.AutoFetchMax {
		return
	}
	root, err := cid.Decode(ref.CID)
	if err != nil {
		return
	}
	c.fetchMu.Lock()
	if c.fetching[ref.CID] {
		c.fetchMu.Unlock()
		return
	}
	c.fetching[ref.CID] = true
	c.fetchMu.Unlock()
	done := func(err error) {
		c.fetchMu.Lock()
		delete(c.fetching, ref.CID)
		c.fetchMu.Unlock()
		if c.fileDropped(ref.CID) {
			c.dropFile(ref.CID) // retracted while it was being fetched
		}
		if err != nil && ch.ctx.Err() == nil {
			c.logf("chat: %s: auto-fetch %s: %v", ch.name, ref.CID, err)
		}
		if c.opts.onAutoFetch != nil {
			c.opts.onAutoFetch(ref.CID, err)
		}
	}
	if !c.bg.Go(func() {
		select {
		case c.fetchSem <- struct{}{}:
			defer func() { <-c.fetchSem }()
		case <-ch.ctx.Done():
			done(ch.ctx.Err())
			return
		}
		ctx, cancel := context.WithTimeout(ch.ctx, autoFetchTimeout)
		defer cancel()
		r, err := c.n.GetFile(ctx, root)
		if err != nil {
			done(err)
			return
		}
		// The size is the sender's claim about the plaintext: never pull
		// more than its ciphertext can be (age header + 16-byte tag per
		// 64 KiB chunk).
		limit := ref.Size + (ref.Size/(64<<10)+1)*16 + 4096
		_, err = io.Copy(io.Discard, io.LimitReader(r, limit))
		r.Close()
		done(err)
	}) {
		done(ErrClosed)
	}
}

// --- progress ---

// progress wraps a reader and emits throttled EvTransfer progress events.
type progress struct {
	c      *Client
	buffer string
	x      Transfer
	verb   string
	r      io.Reader
	last   time.Time
}

func (c *Client) newProgress(buffer string, x Transfer, verb string, r io.Reader) *progress {
	return &progress{c: c, buffer: buffer, x: x, verb: verb, r: r, last: time.Now()}
}

func (p *progress) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.x.Done += int64(n)
	if now := time.Now(); now.Sub(p.last) >= progressEvery && err == nil {
		p.last = now
		p.c.emitXfer(p.buffer, p.x, fmt.Sprintf("%s %s: %d%% (%s/%s)",
			p.verb, p.x.Name, p.x.Percent(), humanSize(p.x.Done), humanSize(p.x.Total)))
	}
	return n, err
}

// stallWatch cancels a transfer when no data arrived for stallTimeout.
type stallWatch struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	mu     sync.Mutex
	last   time.Time
	timer  *time.Timer
}

var errStalled = errors.New("transfer stalled: no data for " + stallTimeout.String() + " (is anyone sharing it online?)")

func newStallWatch(ctx context.Context, cancel context.CancelCauseFunc) *stallWatch {
	s := &stallWatch{ctx: ctx, cancel: cancel, last: time.Now()}
	s.mu.Lock()
	s.timer = time.AfterFunc(stallTimeout, s.check)
	s.mu.Unlock()
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		s.timer.Stop()
		s.mu.Unlock()
	})
	return s
}

func (s *stallWatch) touch() {
	s.mu.Lock()
	s.last = time.Now()
	s.mu.Unlock()
}

func (s *stallWatch) check() {
	s.mu.Lock()
	idle := time.Since(s.last)
	if idle < stallTimeout && s.ctx.Err() == nil {
		s.timer.Reset(stallTimeout - idle)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if idle >= stallTimeout {
		s.cancel(errStalled)
	}
}

// stallReader feeds a stallWatch on every read.
type stallReader struct {
	r io.Reader
	w *stallWatch
}

func (s stallReader) Read(b []byte) (int, error) {
	s.w.touch()
	n, err := s.r.Read(b)
	s.w.touch()
	return n, err
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
