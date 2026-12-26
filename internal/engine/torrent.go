package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"

	"lanehaul/internal/sys"
)

const maxTorrentFile = 32 << 20

// TorrentLink tells magnet links and links to .torrent files from other links.
func TorrentLink(raw string) bool {
	raw = strings.TrimSpace(raw)
	if isMagnet(raw) {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && strings.EqualFold(path.Ext(u.Path), ".torrent")
}

func isMagnet(raw string) bool { return len(raw) > 8 && strings.EqualFold(raw[:8], "magnet:?") }

// CleanLink is NormalizeURL for everything that can be downloaded, magnet links included.
func CleanLink(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !isMagnet(raw) {
		return NormalizeURL(raw)
	}
	if magnetHash(raw) == "" {
		return "", errors.New("That magnet link is not complete, or of a kind that is not supported")
	}
	return raw, nil
}

func magnetHash(raw string) string {
	if !isMagnet(raw) {
		return ""
	}
	m, err := metainfo.ParseMagnetV2Uri(raw)
	if err != nil || !m.InfoHash.Ok {
		return ""
	}
	return m.InfoHash.Value.HexString()
}

type TorrentFile struct {
	Index int    `json:"index"`
	Path  string `json:"path"`
	Size  int64  `json:"size"`
}

type TorrentInfo struct {
	URL   string        `json:"url"` // the magnet link that stands for it from now on
	Name  string        `json:"name"`
	Total int64         `json:"total"`
	Known bool          `json:"known"`
	Files []TorrentFile `json:"files"`
}

// swarm is the shared BitTorrent client. It runs only while something uses it.
type swarm struct {
	mu       sync.Mutex
	client   *torrent.Client
	users    int
	down, up *rate.Limiter
	reading  map[string]*reading
	shares   map[int64]*sharing
}

var swarmSetup func(*torrent.ClientConfig) // tests keep it off the network

type reading struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type sharing struct{ cancel, wait func() }

func newSwarm() *swarm {
	return &swarm{down: newRate(0), up: newRate(0), reading: map[string]*reading{}, shares: map[int64]*sharing{}}
}

func newRate(n int64) *rate.Limiter {
	l := rate.NewLimiter(rate.Inf, 256<<10)
	setRate(l, n)
	return l
}

func setRate(l *rate.Limiter, n int64) {
	if n <= 0 {
		l.SetLimit(rate.Inf)
	} else {
		l.SetLimit(rate.Limit(n))
	}
}

// joinSwarm returns the client, and a function to call when it is no longer needed.
func (m *Manager) joinSwarm() (*torrent.Client, func(), error) {
	s, n := m.swarm, m.network()
	if n.proxyMode == "manual" && n.proxyURL != "" {
		return nil, nil, fatal("Torrents would go around the proxy chosen in Settings and show your address, so they are off. Change the proxy setting to use them.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		cfg := torrent.NewDefaultClientConfig()
		cfg.ListenPort, cfg.Seed = 0, true // whether a finished torrent is shared is decided by keeping or dropping it
		cfg.DownloadRateLimiter, cfg.UploadRateLimiter = s.down, s.up
		cfg.DisableWebtorrent = true
		// Every torrent gets its own storage. Left out, the library puts a database in the current folder.
		spare := storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: filepath.Join(m.home, "torrents"), PieceCompletion: storage.NewMapPieceCompletion()})
		cfg.DefaultStorage = spare
		cfg.HTTPProxy = n.transport.Proxy
		cfg.Slogger = slog.New(slog.DiscardHandler)
		if swarmSetup != nil {
			swarmSetup(cfg)
		}
		c, err := torrent.NewClient(cfg)
		if err != nil {
			return nil, nil, fatal("Could not start torrents: %v", err)
		}
		s.client = c
	}
	s.users++
	return s.client, sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.users--; s.users == 0 {
			s.client.Close()
			s.client = nil
		}
	}), nil
}

func (m *Manager) torrentFile(hash string) string {
	return filepath.Join(m.home, "torrents", hash+".torrent")
}

// SaveTorrent checks the contents of a .torrent file and keeps a copy in home. It returns the magnet link for it.
func SaveTorrent(home string, raw []byte) (string, error) {
	mi, err := metainfo.Load(bytes.NewReader(raw))
	if err != nil {
		return "", errors.New("That is not a torrent file")
	}
	info, err := mi.UnmarshalInfo()
	if err != nil || !info.HasV1() {
		return "", errors.New("That torrent file is damaged, or of a kind that is not supported")
	}
	hash := mi.HashInfoBytes()
	return mi.Magnet(&hash, &info).String(), writeTorrent(home, hash.HexString(), mi)
}

func writeTorrent(home, hash string, mi *metainfo.MetaInfo) error {
	var b bytes.Buffer
	if err := mi.Write(&b); err != nil {
		return err
	}
	file := filepath.Join(home, "torrents", hash+".torrent")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(file+".new", b.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(file+".new", file)
}

// tidyTorrents removes copies of torrents that were looked at but never added.
func (m *Manager) tidyTorrents() {
	used := map[string]bool{}
	for _, d := range m.items {
		used[magnetHash(d.URL)+".torrent"] = true
	}
	all, _ := os.ReadDir(filepath.Join(m.home, "torrents"))
	for _, f := range all {
		if i, err := f.Info(); err == nil && !used[f.Name()] && time.Since(i.ModTime()) > 24*time.Hour {
			_ = os.Remove(filepath.Join(m.home, "torrents", f.Name()))
		}
	}
}

// ReadTorrent lists what is in a torrent: a magnet link, or the address of a .torrent file.
func (m *Manager) ReadTorrent(ctx context.Context, r Request) (*TorrentInfo, error) {
	link, err := CleanLink(r.URL)
	if err != nil {
		return nil, err
	}
	if !isMagnet(link) {
		r.URL, r.Origin, r.Start, r.End = link, link, -1, -1
		resp, err := m.network().Open(ctx, r)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTorrentFile))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if link, err = SaveTorrent(m.home, raw); err != nil {
			return nil, err
		}
	}
	hash := magnetHash(link)
	mi, err := metainfo.LoadFromFile(m.torrentFile(hash))
	if err != nil {
		if mi, err = m.fetchInfo(ctx, link, hash); err != nil {
			return nil, err
		}
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return nil, err
	}
	out := &TorrentInfo{URL: link, Name: info.BestName(), Known: m.Has(link), Files: []TorrentFile{}}
	for i, f := range info.UpvertedFiles() {
		if padding(&f) {
			continue
		}
		out.Files = append(out.Files, TorrentFile{i, f.DisplayPath(&info), f.Length})
		out.Total += f.Length
	}
	return out, nil
}

// fetchInfo asks other computers for the list of files behind a magnet link.
func (m *Manager) fetchInfo(ctx context.Context, link, hash string) (*metainfo.MetaInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	client, leave, err := m.joinSwarm()
	if err != nil {
		return nil, err
	}
	defer leave()
	r := &reading{cancel, make(chan struct{})}
	defer close(r.done)
	m.swarm.mu.Lock()
	m.swarm.reading[hash] = r
	m.swarm.mu.Unlock()
	defer func() {
		m.swarm.mu.Lock()
		if m.swarm.reading[hash] == r {
			delete(m.swarm.reading, hash)
		}
		m.swarm.mu.Unlock()
	}()
	spec, err := torrent.TorrentSpecFromMagnetUri(link)
	if err != nil {
		return nil, err
	}
	spec.DeferStorageOpen = true
	t, fresh, err := client.AddTorrentSpec(spec)
	if err != nil {
		return nil, err
	}
	if fresh {
		defer t.Drop()
	}
	select {
	case <-t.GotInfo():
	case <-t.Closed():
		return nil, errors.New("Stopped")
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("Nobody who has this torrent could be reached. You can add it anyway; it starts when someone appears.")
		}
		return nil, ctx.Err()
	}
	mi := t.Metainfo()
	return &mi, writeTorrent(m.home, hash, &mi)
}

func padding(f *metainfo.FileInfo) bool {
	p := f.BestPath()
	return len(p) > 0 && p[0] == ".pad"
}

func fileKey(f *metainfo.FileInfo) string { return strings.Join(f.BestPath(), "\x00") }

// torrentPaths gives every file a safe place below top. Names in a torrent come from strangers: they may hold
// "..", characters that a system refuses, or two names that some systems see as one.
func torrentPaths(info *metainfo.Info, top string) map[string]string {
	out, used := map[string]string{}, map[string]bool{}
	for _, f := range info.UpvertedFiles() {
		p := top
		for _, part := range f.BestPath() {
			p = filepath.Join(p, titleName(part))
		}
		free, ext := p, filepath.Ext(p)
		for i := 1; used[strings.ToLower(free)] || used[strings.ToLower(free)+".part"] || used[strings.TrimSuffix(strings.ToLower(free), ".part")]; i++ {
			free = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(p, ext), i, ext)
		}
		used[strings.ToLower(free)] = true
		out[fileKey(&f)] = free
	}
	return out
}

func wanted(d *Download, index int) bool { return len(d.Files) == 0 || slices.Contains(d.Files, index) }

// torrentTask downloads one torrent.
type torrentTask struct {
	m      *Manager
	dl     *Download
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	down   *rate.Limiter

	mu      sync.Mutex
	peers   int
	lanes   [][4]int64
	samples []sample
	failure error
}

func newTorrentTask(m *Manager, d *Download) *torrentTask {
	ctx, cancel := context.WithCancel(context.Background())
	return &torrentTask{m: m, dl: d, ctx: ctx, cancel: cancel, done: make(chan struct{}), down: newRate(d.Limit)}
}

func (t *torrentTask) stop()               { t.cancel() }
func (t *torrentTask) wait()               { <-t.done }
func (t *torrentTask) setLimit(n int64)    { setRate(t.down, n) }
func (t *torrentTask) download() *Download { return t.dl }

func (t *torrentTask) stats() (float64, int, [][4]int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return speedOf(t.samples), t.peers, append([][4]int64{}, t.lanes...)
}

func (t *torrentTask) run() {
	began := time.Now()
	var before float64
	t.m.read(func() { before = t.dl.Elapsed })
	err := t.transfer(began, before)
	t.m.ended(t, err, err != nil && t.ctx.Err() != nil, before+time.Since(began).Seconds())
	if err == nil {
		t.m.share(t.dl.ID)
	}
	t.cancel()
	close(t.done)
}

func (t *torrentTask) phase(s string) { t.m.update(func() { t.dl.Phase = s }) }

// openTorrent joins the swarm of a download and opens its files. end must be called unless it fails.
func (m *Manager) openTorrent(ctx context.Context, dl *Download, own *rate.Limiter, failed func(error)) (tor *torrent.Torrent, paths map[string]string, end func(), err error) {
	d, _ := m.Get(dl.ID)
	hash := magnetHash(d.URL)
	m.swarm.mu.Lock()
	r := m.swarm.reading[hash]
	m.swarm.mu.Unlock()
	if r != nil { // someone is looking at its list of files; one torrent cannot be opened twice
		r.cancel()
		<-r.done
	}
	spec, err := torrent.TorrentSpecFromMagnetUri(d.URL)
	if err != nil {
		return nil, nil, nil, fatal("%v", err)
	}
	if mi, e := metainfo.LoadFromFile(m.torrentFile(hash)); e == nil {
		if s, e := torrent.TorrentSpecFromMetaInfoErr(mi); e == nil {
			s.PeerAddrs = append(s.PeerAddrs, spec.PeerAddrs...)
			spec = s
		}
	}
	client, leave, err := m.joinSwarm()
	if err != nil {
		return nil, nil, nil, err
	}
	spec.DeferStorageOpen = true
	tor, _, err = client.AddTorrentSpec(spec)
	if err != nil {
		leave()
		return nil, nil, nil, fatal("%v", err)
	}
	var files storage.ClientImplCloser
	end = sync.OnceFunc(func() {
		tor.Drop()
		if files != nil {
			_ = files.Close()
		}
		leave()
	})
	defer func() {
		if err != nil {
			end()
		}
	}()
	select {
	case <-tor.GotInfo():
	case <-ctx.Done():
		return nil, nil, nil, ctx.Err()
	}
	mi := tor.Metainfo()
	if err = writeTorrent(m.home, hash, &mi); err != nil {
		return nil, nil, nil, err
	}
	info := tor.Info()
	m.placeTorrent(dl, info)
	d, _ = m.Get(dl.ID)
	if err = os.MkdirAll(d.Folder, 0o755); err != nil {
		return nil, nil, nil, fatal("Could not create the folder: %v", err)
	}
	paths = torrentPaths(info, filepath.Join(d.Folder, d.Filename))
	files = storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir: d.Folder,
		FilePathMaker: func(o storage.FilePathMakerOpts) string {
			rel, _ := filepath.Rel(d.Folder, paths[fileKey(o.File)])
			return rel
		},
		// A file that something else shortens would crash a program that has it mapped.
		DisableMmap: true, KeepFileModes: true,
		Logger: slog.New(slog.DiscardHandler),
	})
	tor.SetRateLimiters(own, nil)
	tor.SetOnWriteChunkError(failed)
	if err = tor.OpenStorage(ctx, files); err != nil {
		return nil, nil, nil, fatal("Could not open the files: %v", err)
	}
	keys := map[string]int{}
	for i, f := range info.UpvertedFiles() {
		keys[fileKey(&f)] = i
	}
	for _, f := range tor.Files() {
		fi := f.FileInfo()
		if padding(&fi) || !wanted(&d, keys[fileKey(&fi)]) {
			f.SetPriority(torrent.PiecePriorityNone)
		} else {
			f.SetPriority(torrent.PiecePriorityNormal)
		}
	}
	return tor, paths, end, nil
}

// placeTorrent chooses name, category and folder once. The name must be free: a torrent writes into existing files.
func (m *Manager) placeTorrent(d *Download, info *metainfo.Info) {
	m.update(func() {
		if d.Probed {
			return
		}
		var total, most int64
		main := ""
		for i, f := range info.UpvertedFiles() {
			if padding(&f) || !wanted(d, i) {
				continue
			}
			if total += f.Length; f.Length >= most {
				most, main = f.Length, f.DisplayPath(info)
			}
		}
		if d.Category == "" {
			d.Category = Categorize(main, m.settings.Categories)
		}
		m.place(d)
		name := titleName(info.BestName())
		ext := filepath.Ext(name)
		if info.IsDir() {
			ext = ""
		}
		taken := func(n string) bool {
			for _, p := range []string{n, n + ".part"} {
				if _, err := os.Lstat(filepath.Join(d.Folder, p)); err == nil {
					return true
				}
			}
			for _, o := range m.items {
				if o != d && o.Kind == "torrent" && o.Folder == d.Folder && strings.EqualFold(o.Filename, n) {
					return true
				}
			}
			return false
		}
		free := name
		for i := 1; taken(free); i++ {
			free = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
		}
		d.Filename, d.Total, d.Probed, d.Resumable = free, total, true, true
	})
}

func (t *torrentTask) transfer(began time.Time, before float64) error {
	t.phase("Getting the list of files")
	tor, paths, end, err := t.m.openTorrent(t.ctx, t.dl, t.down, func(err error) {
		t.mu.Lock()
		t.failure = err
		t.mu.Unlock()
	})
	if err != nil {
		return err
	}
	defer end()
	d, _ := t.m.Get(t.dl.ID)
	if free, err := sys.FreeSpace(d.Folder); err == nil && d.Total-d.Received > free {
		return fatal("Not enough space on the disk")
	}
	var chosen []*torrent.File
	want := make([]bool, tor.NumPieces())
	for _, f := range tor.Files() {
		if f.Priority() == torrent.PiecePriorityNone {
			continue
		}
		chosen = append(chosen, f)
		for i := f.BeginPieceIndex(); i < f.EndPieceIndex(); i++ {
			want[i] = true
		}
	}
	base := d.Uploaded
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	for {
		stats := tor.Stats()
		var got int64
		for _, f := range chosen {
			got += f.BytesCompleted()
		}
		lanes, complete, checking := pieceLanes(tor.PieceStateRuns(), want, d.Total)
		now := time.Now()
		t.mu.Lock()
		failure := t.failure
		t.peers, t.lanes = stats.ActivePeers, lanes
		if t.samples = append(t.samples, sample{now, stats.BytesReadUsefulData.Int64()}); len(t.samples) > 12 {
			t.samples = t.samples[1:]
		}
		t.mu.Unlock()
		phase := "Downloading"
		if checking && stats.ActivePeers == 0 {
			phase = "Checking what is already there"
		} else if stats.ActivePeers == 0 && !complete {
			phase = "Looking for others who have it"
		}
		t.m.update(func() {
			t.dl.Phase, t.dl.Received = phase, min(got, t.dl.Total)
			t.dl.Uploaded = base + stats.BytesWrittenData.Int64()
			t.dl.Elapsed = before + now.Sub(began).Seconds()
		})
		if failure != nil {
			return fatal("Could not write to the disk: %v", failure)
		}
		if complete && inPlace(chosen, paths) {
			break
		}
		select {
		case <-t.ctx.Done():
			return t.ctx.Err()
		case <-tick.C:
		}
	}
	for _, f := range chosen {
		fi := f.FileInfo()
		sys.MarkDownloaded(paths[fileKey(&fi)], d.URL)
	}
	end()
	t.m.update(func() {
		t.dl.Received, t.dl.Path = t.dl.Total, filepath.Join(d.Folder, d.Filename)
		t.dl.Sharing = t.m.settings.Share
	})
	if !t.m.Settings().Share {
		t.m.dropLeftovers(d.ID)
	}
	return nil
}

// inPlace is true when every chosen file has its final name.
func inPlace(files []*torrent.File, paths map[string]string) bool {
	for _, f := range files {
		fi := f.FileInfo()
		p := paths[fileKey(&fi)]
		if _, err := os.Stat(p); err == nil {
			continue
		}
		if f.Length() > 0 || os.MkdirAll(filepath.Dir(p), 0o755) != nil || os.WriteFile(p, nil, 0o644) != nil {
			return false
		}
	}
	return true
}

// pieceLanes sums the pieces up into at most 200 stretches for the drawing.
func pieceLanes(runs torrent.PieceStateRuns, want []bool, total int64) (lanes [][4]int64, complete, checking bool) {
	n := 0
	for _, w := range want {
		if w {
			n++
		}
	}
	if n == 0 {
		return [][4]int64{}, true, false
	}
	count := min(200, n)
	type stretch struct {
		all, done int
		busy      bool
	}
	parts := make([]stretch, count)
	complete = true
	piece, seen := 0, 0
	for _, r := range runs {
		for range r.Length {
			if want[piece] {
				p := &parts[seen*count/n]
				p.all++
				if r.Ok && r.Complete {
					p.done++
				} else {
					complete = false
				}
				p.busy = p.busy || r.Partial
				checking = checking || r.Hashing || r.QueuedForHash
				seen++
			}
			piece++
		}
	}
	at := 0
	for _, p := range parts {
		start := int64(math.Round(float64(total) * float64(at) / float64(n)))
		at += p.all
		end := int64(math.Round(float64(total) * float64(at) / float64(n)))
		busy := int64(0)
		if p.busy {
			busy = 1
		}
		lanes = append(lanes, [4]int64{start, start + (end-start)*int64(p.done)/int64(max(1, p.all)), end, busy})
	}
	return lanes, complete, checking
}

// share lets others download a finished torrent until the chosen ratio is reached.
func (m *Manager) share(id int64) {
	d, ok := m.Get(id)
	if !ok || !d.Sharing || d.Status != Done || !m.Settings().Share {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.swarm.mu.Lock()
	if m.swarm.shares[id] != nil {
		m.swarm.mu.Unlock()
		cancel()
		return
	}
	m.swarm.shares[id] = &sharing{cancel, func() { <-done }}
	m.swarm.mu.Unlock()
	go func() {
		defer func() {
			m.swarm.mu.Lock()
			delete(m.swarm.shares, id)
			m.swarm.mu.Unlock()
			close(done)
		}()
		defer cancel()
		var dl *Download
		m.read(func() { dl = m.items[id] })
		if dl == nil {
			return
		}
		tor, _, end, err := m.openTorrent(ctx, dl, nil, func(error) { cancel() })
		if err != nil {
			return
		}
		defer end()
		tor.DisallowDataDownload()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			stats := tor.Stats()
			up := d.Uploaded + stats.BytesWrittenData.Int64()
			ratio, s := float64(up)/float64(max(1, d.Total)), m.Settings()
			ended := !s.Share || ratio >= s.ShareRatio
			note := fmt.Sprintf("sharing, ratio %.1f", ratio)
			if ended {
				note = fmt.Sprintf("shared, ratio %.1f", ratio)
			}
			changed := false
			m.read(func() { changed = dl.Note != note || ended })
			if changed {
				m.update(func() { dl.Uploaded, dl.Note, dl.Sharing = up, note, !ended })
			}
			if ended {
				end()
				m.dropLeftovers(id)
				return
			}
			select {
			case <-ctx.Done():
				m.update(func() { dl.Uploaded = up })
				return
			case <-tick.C:
			}
		}
	}()
}

// StopSharing ends it for good; the files stay.
func (m *Manager) StopSharing(id int64) {
	m.endShare(id)
	was := false
	m.update(func() {
		if d := m.items[id]; d != nil && d.Sharing {
			was, d.Sharing = true, false
			d.Note = strings.Replace(d.Note, "sharing,", "shared,", 1)
		}
	})
	if was {
		m.dropLeftovers(id)
	}
}

func (m *Manager) endShare(id int64) {
	m.swarm.mu.Lock()
	s := m.swarm.shares[id]
	m.swarm.mu.Unlock()
	if s != nil {
		s.cancel()
		s.wait()
	}
}

func (m *Manager) endShares() {
	m.swarm.mu.Lock()
	var ids []int64
	for id := range m.swarm.shares {
		ids = append(ids, id)
	}
	m.swarm.mu.Unlock()
	for _, id := range ids {
		m.endShare(id)
	}
}

// dropLeftovers removes the parts of files that were not chosen but share a piece with one that was.
func (m *Manager) dropLeftovers(id int64) {
	if d, ok := m.Get(id); ok {
		m.dropTorrent(d, func(i int) bool { return !wanted(&d, i) })
	}
}

// dropTorrent deletes files of a torrent, and folders of it that end up empty. It touches nothing else.
func (m *Manager) dropTorrent(d Download, which func(index int) bool) {
	if !d.Probed || d.Folder == "" || d.Filename == "" {
		return // nothing was written yet
	}
	mi, err := metainfo.LoadFromFile(m.torrentFile(magnetHash(d.URL)))
	if err != nil {
		return
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return
	}
	top := filepath.Join(d.Folder, d.Filename)
	paths := torrentPaths(&info, top)
	for i, f := range info.UpvertedFiles() {
		if !which(i) && !padding(&f) {
			continue
		}
		p := paths[fileKey(&f)]
		_ = os.Remove(p)
		_ = os.Remove(p + ".part")
		for dir := filepath.Dir(p); len(dir) >= len(top) && info.IsDir(); dir = filepath.Dir(dir) {
			if os.Remove(dir) != nil { // fails when something is still in it
				break
			}
		}
	}
}
