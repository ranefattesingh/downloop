package engine

import (
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"downloop/internal/sys"
)

const (
	chunk    = 64 << 10
	minSplit = 512 << 10 // a split leaves each half 256 KiB, well above one chunk

	Queued = "queued"
	Active = "active"
	Paused = "paused"
	Done   = "done"
	Failed = "error"
)

// Download is one entry in the list. The manager's lock guards every field.
type Download struct {
	ID          int64      `json:"id"`
	URL         string     `json:"url"`
	Kind        string     `json:"kind"` // file, media or torrent
	Filename    string     `json:"filename"`
	Folder      string     `json:"folder"`
	Category    string     `json:"category"`
	Queue       string     `json:"queue"`
	Status      string     `json:"status"`
	Phase       string     `json:"phase"`
	Error       string     `json:"error"`
	Total       int64      `json:"total"` // -1 = unknown
	Received    int64      `json:"received"`
	Segments    [][3]int64 `json:"segments"` // start, position, end
	Resumable   bool       `json:"resumable"`
	Probed      bool       `json:"probed"`
	ETag        string     `json:"etag"`
	Modified    string     `json:"modified"`
	Path        string     `json:"path"`
	Part        string     `json:"part"`
	Referer     string     `json:"referer"`
	Cookies     string     `json:"cookies"`
	Agent       string     `json:"agent"`
	User        string     `json:"user"`
	Password    string     `json:"password"`
	Connections int        `json:"connections"`
	Limit       int64      `json:"limit"`
	Checksum    string     `json:"checksum"`
	MediaFormat string     `json:"mediaFormat"`
	Note        string     `json:"note"`
	Subtitles   string     `json:"subtitles"` // languages, such as "en, fr"
	AutoSubs    bool       `json:"autoSubs"`  // captions made by the site will do
	EmbedSubs   bool       `json:"embedSubs"` // inside the video instead of next to it
	Extras      []string   `json:"extras"`    // files that belong to this one, such as subtitles
	Files       []int      `json:"files"`     // the chosen files of a torrent; none means all
	Uploaded    int64      `json:"uploaded"`
	Sharing     bool       `json:"sharing"`
	Added       time.Time  `json:"added"`
	Finished    time.Time  `json:"finished"`
	Elapsed     float64    `json:"elapsed"`
	Order       int64      `json:"order"`
}

// fatalError ends the download; anything else is retried.
type fatalError struct{ msg string }

func (e fatalError) Error() string { return e.msg }

func fatal(format string, a ...any) error { return fatalError{fmt.Sprintf(format, a...)} }

var errRangeIgnored = errors.New("The server did not honour the requested range")

// Limiter is shared by many readers: each books the next free time slot.
type Limiter struct {
	rate atomic.Int64
	mu   sync.Mutex
	next time.Time
}

func (l *Limiter) Take(ctx context.Context, n int) error {
	rate := l.rate.Load()
	if rate <= 0 {
		return nil
	}
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	wait := l.next.Sub(now)
	l.next = l.next.Add(time.Duration(float64(n) / float64(rate) * float64(time.Second)))
	l.mu.Unlock()
	return sleep(ctx, wait)
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type segment struct {
	start, pos, end int64
	busy            bool
}

func (s *segment) left() int64 { return s.end - s.pos }

type sample struct {
	at  time.Time
	got int64
}

type runner interface {
	stop()
	wait()
	stats() (speed float64, workers int, lanes [][4]int64)
	setLimit(int64)
	download() *Download
}

// task runs one file download.
type task struct {
	m      *Manager
	dl     *Download
	ctx    context.Context
	cancel context.CancelFunc
	own    Limiter
	done   chan struct{}
	wake   chan struct{}
	wg     sync.WaitGroup
	file   *os.File

	mu       sync.Mutex
	req      Request // URL is the last good address after redirects, or empty
	total    int64
	ranged   bool
	encoding string
	segs     []*segment
	workers  int
	cap      int
	failure  error
	samples  []sample
}

func newTask(m *Manager, dl *Download) *task {
	ctx, cancel := context.WithCancel(context.Background())
	t := &task{m: m, dl: dl, ctx: ctx, cancel: cancel, done: make(chan struct{}), wake: make(chan struct{}, 1),
		cap: max(1, min(32, dl.Connections)), total: dl.Total, ranged: dl.Resumable,
		req: Request{Origin: dl.URL, Referer: dl.Referer, Cookies: dl.Cookies, Agent: dl.Agent,
			User: dl.User, Password: dl.Password}}
	t.own.rate.Store(dl.Limit)
	for _, s := range dl.Segments {
		t.segs = append(t.segs, &segment{start: s[0], pos: s[1], end: s[2]})
	}
	return t
}

func (t *task) stop()               { t.cancel() }
func (t *task) wait()               { <-t.done }
func (t *task) setLimit(n int64)    { t.own.rate.Store(n) }
func (t *task) download() *Download { return t.dl }

func (t *task) stats() (float64, int, [][4]int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	lanes := make([][4]int64, len(t.segs))
	for i, s := range t.segs {
		lanes[i] = [4]int64{s.start, s.pos, s.end, 0}
		if s.busy {
			lanes[i][3] = 1
		}
	}
	return speedOf(t.samples), t.workers, lanes
}

func speedOf(s []sample) float64 {
	if len(s) < 2 {
		return 0
	}
	a, b := s[0], s[len(s)-1]
	if d := b.at.Sub(a.at).Seconds(); d > 0.2 {
		return max(0, float64(b.got-a.got)/d)
	}
	return 0
}

func (t *task) received() (n int64) {
	for _, s := range t.segs {
		n += s.pos - s.start
	}
	return
}

func (t *task) run() {
	began, before := time.Now(), t.dl.Elapsed
	err := t.transfer(began, before)
	stopped := t.ctx.Err() != nil
	t.cancel()
	t.wg.Wait()
	if err == nil {
		t.ctx, t.cancel = context.WithCancel(context.Background()) // workers are gone; verifying may be stopped too
		stopped = false
		err = t.finish()
	} else if t.file != nil {
		t.checkpoint()
	}
	if t.file != nil {
		t.file.Close()
	}
	t.m.ended(t, err, stopped, before+time.Since(began).Seconds())
	close(t.done)
}

func (t *task) transfer(began time.Time, before float64) error {
	var first *Response
	part := t.dl.Part
	if t.ranged && len(t.segs) > 0 && part != "" {
		t.file, _ = os.OpenFile(part, os.O_RDWR, 0o644)
	}
	if t.file == nil {
		var err error
		if first, err = t.probe(); err != nil {
			return err
		}
	}
	t.m.update(func() { t.dl.Phase = "Downloading" })
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	saved := time.Now()
	for {
		t.spawn(first)
		first = nil
		select {
		case <-t.ctx.Done():
			return t.ctx.Err()
		case <-tick.C:
		case <-t.wake:
		}
		t.mu.Lock()
		got, failure, idle, complete := t.received(), t.failure, t.workers == 0, true
		for _, s := range t.segs {
			complete = complete && s.left() <= 0
		}
		now := time.Now()
		if n := len(t.samples); n == 0 || now.Sub(t.samples[n-1].at) > 150*time.Millisecond {
			if t.samples = append(t.samples, sample{now, got}); len(t.samples) > 24 {
				t.samples = t.samples[1:]
			}
		}
		t.mu.Unlock()
		t.m.update(func() { t.dl.Received, t.dl.Elapsed = got, before+now.Sub(began).Seconds() })
		if failure != nil {
			return failure
		}
		if idle && complete {
			return nil
		}
		if now.Sub(saved) > 2*time.Second {
			t.checkpoint()
			saved = time.Now()
		}
	}
}

// checkpoint records progress only for bytes already flushed, so a crash never overstates it.
func (t *task) checkpoint() {
	t.mu.Lock()
	snap, got := make([][3]int64, len(t.segs)), t.received()
	for i, s := range t.segs {
		snap[i] = [3]int64{s.start, s.pos, s.end}
	}
	t.mu.Unlock()
	if t.file.Sync() == nil {
		t.m.update(func() { t.dl.Segments, t.dl.Received = snap, got })
	}
}

func (t *task) open(start, end int64, validator string) (*Response, error) {
	t.mu.Lock()
	r := t.req
	t.mu.Unlock()
	if r.URL == "" {
		r.URL = r.Origin
	}
	r.Start, r.End, r.Validator = start, end, validator
	resp, err := t.m.network().Open(t.ctx, r)
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		t.req.URL = "" // signed addresses expire: go through the original link next time
		return nil, err
	}
	t.req.URL = resp.URL
	return resp, nil
}

// probe makes the first request. Its body is kept and becomes the first segment's stream.
func (t *task) probe() (*Response, error) {
	var resp *Response
	for tries := 1; ; tries++ {
		var err error
		if resp, err = t.open(0, -1, ""); err == nil {
			break
		}
		var he *HTTPError
		if errors.As(err, &he) && (he.Status == 400 || he.Status == 416 || he.Status == 501) {
			if resp, err = t.open(-1, -1, ""); err == nil {
				break
			}
		}
		if t.ctx.Err() != nil {
			return nil, t.ctx.Err()
		}
		permanent := errors.As(err, &he) && he.Status >= 400 && he.Status < 500 &&
			he.Status != 408 && he.Status != 425 && he.Status != 429
		if permanent || tries > t.m.maxRetries() {
			return nil, err
		}
		if err = t.backoff(tries, err); err != nil {
			return nil, err
		}
	}
	h := resp.Header
	t.total, t.ranged = -1, false
	if s, _, total, ok := parseRange(h.Get("Content-Range")); ok && resp.Status == 206 && s == 0 && total >= 0 {
		t.total, t.ranged = total, true
	} else if n, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64); err == nil {
		t.total = n
	}
	var free, folder = int64(0), ""
	t.m.update(func() {
		d := t.dl
		if d.Filename == "" {
			d.Filename = GuessName(resp.URL, h)
		}
		lower := strings.ToLower(d.Filename)
		if e := strings.ToLower(h.Get("Content-Encoding")); (e == "gzip" || e == "x-gzip" || e == "deflate") &&
			!strings.HasSuffix(lower, ".gz") && !strings.HasSuffix(lower, ".tgz") {
			t.encoding, t.total, t.ranged = e, -1, false
		}
		d.ETag, d.Modified = h.Get("ETag"), h.Get("Last-Modified")
		if strings.HasPrefix(d.ETag, "W/") {
			d.ETag = ""
		}
		t.m.place(d)
		d.Total, d.Resumable, d.Probed = t.total, t.ranged, true
		d.Part = filepath.Join(d.Folder, fmt.Sprintf(".downloop-%d.part", d.ID))
		d.Segments, d.Received = nil, 0
		folder = d.Folder
	})
	fail := func(err error) (*Response, error) {
		resp.Body.Close()
		return nil, err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return fail(fatal("Could not create the folder: %v", err))
	}
	if free, _ = sys.FreeSpace(folder); free > 0 && t.total > free {
		return fail(fatal("Not enough free space on the disk"))
	}
	f, err := os.OpenFile(t.dl.Part, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fail(fatal("Could not write to the folder: %v", err))
	}
	t.file = f
	if t.total > 0 {
		sys.Sparse(f)
		if err := f.Truncate(t.total); err != nil {
			return fail(fatal("Could not write to the disk: %v", err))
		}
	}
	end := t.total
	if end < 0 {
		end = 1 << 62
	}
	if resp, err = t.decode(resp); err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.segs = []*segment{{end: end}}
	t.mu.Unlock()
	return resp, nil
}

type decoded struct {
	io.Reader
	io.Closer
}

func (t *task) decode(r *Response) (*Response, error) {
	if t.encoding == "" {
		return r, nil
	}
	var in io.Reader
	var err error
	if t.encoding == "deflate" {
		in, err = zlib.NewReader(r.Body)
	} else {
		in, err = gzip.NewReader(r.Body)
	}
	if err != nil {
		r.Body.Close()
		return nil, err
	}
	r.Body = decoded{in, r.Body}
	return r, nil
}

// claim returns an idle segment, else the tail half of the largest one, else nil. Needs t.mu.
func (t *task) claim() *segment {
	var pick, big *segment
	at := 0
	for i, s := range t.segs {
		if !s.busy && s.left() > 0 && pick == nil {
			pick = s
		}
		if big == nil || s.left() > big.left() {
			big, at = s, i
		}
	}
	if pick == nil {
		if !t.ranged || big == nil || big.left() < minSplit {
			return nil
		}
		mid := big.pos + big.left()/2
		pick = &segment{start: mid, pos: mid, end: big.end}
		big.end = mid
		t.segs = append(t.segs[:at+1], append([]*segment{pick}, t.segs[at+1:]...)...)
	}
	pick.busy = true
	return pick
}

func (t *task) spawn(first *Response) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for t.failure == nil && t.workers < t.cap && (t.ranged || t.workers == 0) {
		seg := t.claim()
		if seg == nil {
			break
		}
		t.workers++
		t.wg.Add(1)
		go t.worker(seg, first)
		first = nil
	}
	if first != nil {
		first.Body.Close()
	}
}

func (t *task) worker(seg *segment, resp *Response) {
	defer t.wg.Done()
	err := t.work(&seg, resp)
	t.mu.Lock()
	if seg != nil {
		seg.busy = false
	}
	if err != nil && t.ctx.Err() == nil && t.failure == nil {
		t.failure = err
	}
	t.workers--
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *task) work(cur **segment, resp *Response) error {
	buf, tries := make([]byte, chunk), 0
	for *cur != nil {
		seg := *cur
		before := seg.pos
		var err error
		if resp == nil {
			resp, err = t.reopen(seg)
		}
		if err == nil {
			err = t.pump(seg, resp, buf)
		}
		if resp != nil {
			resp.Body.Close()
			resp = nil
		}
		if t.ctx.Err() != nil {
			return t.ctx.Err()
		}
		if err == nil {
			tries = 0
			t.mu.Lock()
			seg.busy = false
			*cur = nil
			if t.workers <= t.cap {
				*cur = t.claim()
			}
			t.mu.Unlock()
			continue
		}
		if errors.As(err, new(fatalError)) {
			return err
		}
		if tries++; seg.pos > before {
			tries = 1
		}
		if t.yield(err, tries) {
			return nil
		}
		if errors.Is(err, errRangeIgnored) {
			return fatal("The file changed on the server, so it cannot be resumed. Use Start over.")
		}
		limit := t.m.maxRetries()
		if he := (*HTTPError)(nil); errors.As(err, &he) && (he.Status == 401 || he.Status == 403 || he.Status == 404 || he.Status == 410) {
			limit = 2
		}
		if tries > limit {
			return err
		}
		if !t.ranged { // the server only sends whole files
			t.mu.Lock()
			seg.pos = seg.start
			t.mu.Unlock()
		}
		if err := t.backoff(tries, err); err != nil {
			return err
		}
	}
	return nil
}

// yield gives up one connection while others still work: some servers refuse extra ones.
func (t *task) yield(err error, tries int) bool {
	refused := errors.As(err, new(*HTTPError)) || errors.Is(err, errRangeIgnored) || tries >= 3
	t.mu.Lock()
	defer t.mu.Unlock()
	if refused && t.workers > 1 {
		t.cap = max(1, min(t.cap, t.workers-1))
		return true
	}
	return false
}

func (t *task) reopen(seg *segment) (*Response, error) {
	if !t.ranged {
		resp, err := t.open(-1, -1, "")
		if err != nil {
			return nil, err
		}
		return t.decode(resp)
	}
	validator := ""
	if !strings.HasPrefix(t.req.Origin, "ftp") {
		t.m.read(func() {
			if validator = t.dl.ETag; validator == "" {
				validator = t.dl.Modified
			}
		})
	}
	t.mu.Lock()
	from, to := seg.pos, seg.end
	t.mu.Unlock()
	resp, err := t.open(from, to, validator)
	if err != nil {
		return nil, err
	}
	s, _, total, ok := parseRange(resp.Header.Get("Content-Range"))
	if resp.Status != 206 || !ok || s != from || total >= 0 && total != t.total {
		resp.Body.Close()
		return nil, errRangeIgnored
	}
	return resp, nil
}

func (t *task) backoff(tries int, err error) error {
	wait := min(30*time.Second, 500*time.Millisecond<<min(tries, 6))
	if he := (*HTTPError)(nil); errors.As(err, &he) && he.RetryAfter > 0 {
		wait = min(time.Minute, max(wait, he.RetryAfter))
	}
	return sleep(t.ctx, wait)
}

func (t *task) pump(seg *segment, resp *Response, buf []byte) error {
	shared := &t.m.limiter
	for {
		t.mu.Lock()
		left := seg.left()
		t.mu.Unlock()
		if left <= 0 {
			return nil
		}
		size := int64(chunk)
		for _, r := range []int64{shared.rate.Load(), t.own.rate.Load()} {
			if r > 0 {
				size = min(size, max(1024, r/20))
			}
		}
		n, err := resp.Body.Read(buf[:size])
		if n > 0 {
			if e := shared.Take(t.ctx, n); e != nil {
				return e
			}
			if e := t.own.Take(t.ctx, n); e != nil {
				return e
			}
			t.mu.Lock() // a split may have moved the end
			keep, at := min(int64(n), seg.left()), seg.pos
			t.mu.Unlock()
			if _, e := t.file.WriteAt(buf[:keep], at); e != nil {
				return fatal("Could not write to the disk: %v", e)
			}
			t.mu.Lock()
			seg.pos += keep
			t.mu.Unlock()
		}
		if err == nil {
			continue
		}
		t.mu.Lock()
		if err == io.EOF && t.total < 0 { // unknown size: this is the end, so close the segment
			seg.end, err = seg.pos, nil
		} else if seg.left() <= 0 {
			err = nil
		} else if err == io.EOF {
			err = errors.New("The connection closed early")
		}
		t.mu.Unlock()
		if err != nil {
			return friendly(err, "")
		}
		return nil
	}
}

func (t *task) finish() error {
	size := t.received()
	if err := t.file.Truncate(size); err != nil {
		return fatal("Could not write to the disk: %v", err)
	}
	if err := t.file.Sync(); err != nil {
		return fatal("Could not write to the disk: %v", err)
	}
	t.file.Close() // Windows cannot rename an open file
	t.file = nil
	var part, folder, name, sum string
	t.m.update(func() {
		d := t.dl
		d.Received, d.Total = size, size
		part, folder, name, sum = d.Part, d.Folder, d.Filename, d.Checksum
		if sum != "" {
			d.Phase = "Verifying"
		}
	})
	if sum != "" {
		if err := verify(t.ctx, part, sum); err != nil {
			return err
		}
	}
	t.m.nameMu.Lock()
	defer t.m.nameMu.Unlock()
	final := uniquePath(filepath.Join(folder, name))
	if err := os.Rename(part, final); err != nil {
		return fatal("Could not save the file: %v", err)
	}
	sys.MarkDownloaded(final, t.req.Origin)
	t.m.update(func() {
		t.dl.Path, t.dl.Filename, t.dl.Part, t.dl.Segments = final, filepath.Base(final), "", nil
	})
	return nil
}

func verify(ctx context.Context, path, checksum string) error {
	algo, want, ok := strings.Cut(strings.ToLower(strings.TrimSpace(checksum)), ":")
	if !ok {
		algo, want = "", algo
	}
	want = strings.TrimSpace(want)
	if algo = strings.ReplaceAll(algo, "-", ""); algo == "" {
		algo = map[int]string{32: "md5", 40: "sha1", 64: "sha256", 128: "sha512"}[len(want)]
	}
	var h hash.Hash
	switch algo {
	case "md5":
		h = md5.New()
	case "sha1":
		h = sha1.New()
	case "sha256":
		h = sha256.New()
	case "sha512":
		h = sha512.New()
	default:
		return fatal("The checksum is not a valid MD5, SHA-1, SHA-256 or SHA-512 value")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 1<<20)
	for {
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fatal("Checksum mismatch: the file's %s is %s", strings.ToUpper(algo), got)
	}
	return nil
}
