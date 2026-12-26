package engine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"downloop/internal/sys"
)

type Queue struct {
	Name       string `json:"name"`
	Concurrent int    `json:"concurrent"`
	Running    bool   `json:"running"`
	Scheduled  bool   `json:"scheduled"`
	Start      string `json:"start"` // HH:MM
	Stop       string `json:"stop"`
	Days       []int  `json:"days"` // 0 = Sunday
	OnFinish   string `json:"onFinish"`
	Command    string `json:"command"`
	Was        string `json:"was,omitempty"` // previous name, only sent when saving edits
	worked     bool
}

func NewQueue(name string, concurrent int) *Queue {
	return &Queue{Name: name, Concurrent: concurrent, Start: "01:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, OnFinish: "none"}
}

type Settings struct {
	Folder          string     `json:"folder"`
	CategoryFolders bool       `json:"categoryFolders"`
	Connections     int        `json:"connections"`
	MaxRetries      int        `json:"maxRetries"`
	Timeout         int        `json:"timeout"`
	Limit           int64      `json:"limit"`
	LimitOn         bool       `json:"limitOn"`
	UserAgent       string     `json:"userAgent"`
	ProxyMode       string     `json:"proxyMode"`
	ProxyURL        string     `json:"proxyUrl"`
	Logins          []Login    `json:"logins"`
	Categories      []Category `json:"categories"`
	Clipboard       bool       `json:"clipboard"`
	Notify          bool       `json:"notify"`
	AskBrowser      bool       `json:"askBrowser"`
	CloseToTray     bool       `json:"closeToTray"`
	ResumeOnStart   bool       `json:"resumeOnStart"`
	Autostart       bool       `json:"autostart"`
	Theme           string     `json:"theme"`
	ScanCommand     string     `json:"scanCommand"`
	Port            int        `json:"port"`
	CaptureMinKB    int        `json:"captureMinKb"`
	Share           bool       `json:"share"` // keep finished torrents available to others
	ShareRatio      float64    `json:"shareRatio"`
	UploadLimit     int64      `json:"uploadLimit"`
}

func defaults() Settings {
	return Settings{Folder: sys.DownloadDir(), CategoryFolders: true, Connections: 8, MaxRetries: 10, Timeout: 30,
		UserAgent: DefaultUA, ProxyMode: "system", Logins: []Login{}, Categories: defaultCategories(), Clipboard: true, Notify: true,
		AskBrowser: true, CloseToTray: true, ResumeOnStart: true, Theme: "system", Port: 47615, CaptureMinKB: 512, ShareRatio: 1}
}

func (s *Settings) clean() {
	s.Connections = max(1, min(32, s.Connections))
	s.MaxRetries = max(0, min(100, s.MaxRetries))
	s.Timeout = max(5, min(300, s.Timeout))
	s.Limit = max(0, s.Limit)
	s.LimitOn = s.LimitOn && s.Limit > 0
	s.UploadLimit = max(0, s.UploadLimit)
	s.ShareRatio = max(0.1, min(1000, s.ShareRatio))
	if s.Folder == "" {
		s.Folder = sys.DownloadDir()
	}
	if s.Port < 1024 || s.Port > 65535 {
		s.Port = 47615
	}
	if s.Logins == nil {
		s.Logins = []Login{}
	}
	if s.Categories == nil {
		s.Categories = []Category{}
	}
}

type state struct {
	Settings  Settings    `json:"settings"`
	Queues    []*Queue    `json:"queues"`
	Downloads []*Download `json:"downloads"`
}

// Event is "done", "error" or "queue".
type Event struct {
	Name     string
	Download Download
	Queue    Queue
}

// Manager owns every download. mu guards the downloads, queues and settings.
type Manager struct {
	home     string
	listener func(Event)
	limiter  Limiter
	nameMu   sync.Mutex
	saveMu   sync.Mutex
	swarm    *swarm

	mu        sync.Mutex
	settings  Settings
	queues    []*Queue
	items     map[int64]*Download
	tasks     map[int64]runner
	net       *Net
	dirty     bool
	closing   bool
	lastID    int64
	lastPlace int64
	minute    string

	quit   chan struct{}
	ticker sync.WaitGroup
}

func HomeDir() string {
	if p := os.Getenv("DOWNLOOP_HOME"); p != "" {
		return p
	}
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "downloop")
}

func readState(home string) (*state, error) {
	st := &state{Settings: defaults()}
	raw, err := os.ReadFile(filepath.Join(home, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, st)
	}
	return st, err
}

// SavedPort is the port a running copy would listen on.
func SavedPort(home string) int {
	if st, err := readState(home); err == nil {
		return st.Settings.Port
	}
	return defaults().Port
}

func OpenManager(home string, listener func(Event)) (*Manager, error) {
	return openManager(home, listener, true)
}

func openManager(home string, listener func(Event), tick bool) (*Manager, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	st, err := readState(home)
	if err != nil { // keep the damaged file for the user instead of overwriting it
		file := filepath.Join(home, "state.json")
		if e := os.Rename(file, file+".damaged-"+time.Now().Format("20060102-150405")); e != nil {
			return nil, err
		}
		st = &state{Settings: defaults()}
	}
	m := &Manager{home: home, listener: listener, settings: st.Settings, queues: st.Queues,
		items: map[int64]*Download{}, tasks: map[int64]runner{}, swarm: newSwarm(), quit: make(chan struct{})}
	if m.listener == nil {
		m.listener = func(Event) {}
	}
	if len(m.queues) == 0 {
		m.queues = []*Queue{NewQueue("Main", 3), NewQueue("Overnight", 1)}
	}
	m.applyLocked()
	var resume, share []int64
	for _, d := range st.Downloads {
		if d.Status == Active {
			d.Status, d.Phase = Paused, ""
			resume = append(resume, d.ID)
		}
		if d.Sharing && d.Status == Done {
			share = append(share, d.ID)
		}
		m.items[d.ID] = d
		m.lastID = max(m.lastID, d.ID)
	}
	m.tidyTorrents()
	for _, id := range share {
		m.share(id)
	}
	if m.settings.ResumeOnStart {
		for _, id := range resume {
			m.Start(id)
		}
	}
	if tick {
		m.ticker.Add(1)
		go func() {
			defer m.ticker.Done()
			t := time.NewTicker(400 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-m.quit:
					return
				case now := <-t.C:
					m.tick(now)
				}
			}
		}()
	}
	return m, nil
}

func (m *Manager) update(f func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f()
	m.dirty = true
}

func (m *Manager) read(f func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f()
}

func (m *Manager) network() (n *Net)   { m.read(func() { n = m.net }); return }
func (m *Manager) maxRetries() (n int) { m.read(func() { n = m.settings.MaxRetries }); return }
func (m *Manager) Network() *Net       { return m.network() }

// Save writes the state to a new file and swaps it in, so a crash leaves the old one whole.
func (m *Manager) Save() error {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	m.mu.Lock()
	st := state{m.settings, m.queues, m.sorted()}
	raw, err := json.Marshal(st)
	m.dirty = false
	m.mu.Unlock()
	if err != nil {
		return err
	}
	file := filepath.Join(m.home, "state.json")
	f, err := os.OpenFile(file+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(file+".new", file)
	}
	return err
}

func (m *Manager) sorted() []*Download {
	out := make([]*Download, 0, len(m.items))
	for _, d := range m.items {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *Manager) applyLocked() {
	m.settings.clean()
	s := &m.settings
	m.net = NewNet(s.ProxyMode, s.ProxyURL, s.UserAgent, time.Duration(s.Timeout)*time.Second, s.Logins)
	rate := int64(0)
	if s.LimitOn {
		rate = s.Limit
	}
	m.limiter.rate.Store(rate)
	setRate(m.swarm.down, rate)
	setRate(m.swarm.up, s.UploadLimit)
	m.dirty = true
}

func (m *Manager) Settings() (s Settings) {
	m.read(func() {
		s = m.settings
		s.Logins, s.Categories = slices.Clone(s.Logins), slices.Clone(s.Categories)
	})
	return
}

func (m *Manager) Configure(change func(*Settings)) {
	m.update(func() { change(&m.settings); m.applyLocked() })
	_ = m.Save()
}

// place fills in category and folder once the name is known. Needs mu.
func (m *Manager) place(d *Download) {
	if d.Category == "" {
		if d.Category = "Video"; d.Kind != "media" {
			d.Category = Categorize(d.Filename, m.settings.Categories)
		}
	}
	if d.Folder == "" {
		d.Folder = m.folderFor(d.Category)
	}
}

func (m *Manager) folderFor(category string) string {
	if m.settings.CategoryFolders {
		for _, c := range m.settings.Categories {
			if c.Name == category {
				if filepath.IsAbs(c.Folder) {
					return c.Folder
				}
				return filepath.Join(m.settings.Folder, c.Folder)
			}
		}
	}
	return m.settings.Folder
}

func (m *Manager) FolderFor(category string) (p string) {
	m.read(func() { p = m.folderFor(category) })
	return
}

// ended records how a task finished. The status changes together with leaving the task list.
func (m *Manager) ended(t runner, err error, stopped bool, elapsed float64) {
	d, scan := t.download(), ""
	var snap Download
	m.update(func() {
		d.Elapsed, d.Phase = elapsed, ""
		switch {
		case err == nil:
			d.Status, d.Finished, d.Error = Done, time.Now(), ""
			scan = m.settings.ScanCommand
		case stopped:
			d.Status = Paused
			if m.closing && m.settings.ResumeOnStart {
				d.Status = Active // continues at the next start
			}
		default:
			d.Status, d.Error = Failed, err.Error()
		}
		if m.tasks[d.ID] == t {
			delete(m.tasks, d.ID)
		}
		snap = *d
	})
	switch snap.Status {
	case Done:
		go func() {
			if scan != "" {
				m.scan(d, snap.Path, scan)
			}
			m.listener(Event{Name: "done", Download: snap})
		}()
	case Failed:
		go m.listener(Event{Name: "error", Download: snap})
	}
}

func (m *Manager) scan(d *Download, path, command string) {
	quoted := `"` + path + `"`
	if os.PathSeparator == '/' {
		quoted = "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	}
	if strings.Contains(command, "{file}") {
		command = strings.ReplaceAll(command, "{file}", quoted)
	} else {
		command += " " + quoted
	}
	note := "Virus scan: clean"
	if err := sys.Shell(command).Run(); err != nil {
		note = "Virus scan reported a problem: " + err.Error()
	}
	m.update(func() { d.Note = note })
}

// nextOrder is a place at the end of the line. The Windows clock ticks slower than links are added, so the
// time alone would give several the same place. Needs mu.
func (m *Manager) nextOrder() int64 {
	m.lastPlace = max(time.Now().UnixNano(), m.lastPlace+1)
	return m.lastPlace
}

// Add puts a download in the list; only the option fields of `d` are used.
func (m *Manager) Add(d Download, start bool) (int64, error) {
	link, err := CleanLink(d.URL)
	if err != nil {
		return 0, err
	}
	if isMagnet(link) {
		if d.Kind = "torrent"; m.Has(link) {
			return 0, errors.New("That torrent is already in your list")
		}
	}
	n := &Download{URL: link, Kind: d.Kind, Folder: strings.TrimSpace(d.Folder), Category: d.Category, Queue: d.Queue,
		Status: Queued, Total: -1, Referer: d.Referer, Cookies: d.Cookies, Agent: d.Agent, User: d.User,
		Password: d.Password, Connections: d.Connections, Limit: max(0, d.Limit), Checksum: strings.TrimSpace(d.Checksum),
		MediaFormat: d.MediaFormat, Subtitles: d.Subtitles, AutoSubs: d.AutoSubs, EmbedSubs: d.EmbedSubs, Added: time.Now()}
	if n.Folder != "" && !filepath.IsAbs(n.Folder) {
		return 0, errors.New("Choose a full folder path")
	}
	if n.Kind == "torrent" {
		if !isMagnet(link) {
			return 0, errors.New("That is not a torrent")
		}
		if n.Files = slices.Clone(d.Files); d.Total > 0 {
			n.Total = d.Total
		}
	} else if n.Kind != "media" {
		if n.Kind = "file"; d.Kind == "" && MediaLink(link) != "" {
			n.Kind = "media"
		}
	}
	if strings.TrimSpace(d.Filename) != "" {
		if n.Filename = SafeName(d.Filename); n.Kind != "file" {
			n.Filename = titleName(d.Filename) // a slash in a title is not a folder
		}
	}
	m.update(func() {
		if n.Connections < 1 {
			n.Connections = m.settings.Connections
		}
		if m.queue(n.Queue) == nil {
			n.Queue = m.queues[0].Name
		}
		m.lastID++
		n.ID = m.lastID
		n.Order = m.nextOrder()
		m.items[n.ID] = n
	})
	if start {
		m.Start(n.ID)
	}
	return n.ID, nil
}

func (m *Manager) Has(link string) (found bool) {
	link, _ = CleanLink(link)
	hash := magnetHash(link) // one torrent has many magnet links
	m.read(func() {
		for _, d := range m.items {
			found = found || d.URL == link || (hash != "" && magnetHash(d.URL) == hash)
		}
	})
	return
}

func (m *Manager) Get(id int64) (d Download, ok bool) {
	m.read(func() {
		if p := m.items[id]; p != nil {
			d, ok = *p, true
		}
	})
	return
}

func (m *Manager) Start(id int64) {
	m.update(func() {
		d := m.items[id]
		if d == nil || m.tasks[id] != nil || d.Status == Done || m.closing {
			return
		}
		d.Status, d.Phase, d.Error = Active, "Connecting", ""
		switch d.Kind {
		case "media":
			t := newMediaTask(m, d)
			m.tasks[id] = t
			go t.run()
		case "torrent":
			t := newTorrentTask(m, d)
			m.tasks[id] = t
			go t.run()
		default:
			t := newTask(m, d)
			m.tasks[id] = t
			go t.run()
		}
	})
}

func (m *Manager) task(id int64) (t runner) {
	m.read(func() { t = m.tasks[id] })
	return
}

func (m *Manager) Pause(id int64) {
	if t := m.task(id); t != nil {
		t.stop()
		return
	}
	m.update(func() {
		if d := m.items[id]; d != nil && d.Status == Queued {
			d.Status = Paused
		}
	})
}

func (m *Manager) Enqueue(id int64, queue string) {
	m.update(func() {
		d := m.items[id]
		if d == nil {
			return
		}
		if m.queue(queue) != nil {
			d.Queue = queue
		}
		if m.tasks[id] == nil && d.Status != Done {
			d.Status, d.Error, d.Order = Queued, "", m.nextOrder()
		}
	})
}

func (m *Manager) halt(id int64) {
	if t := m.task(id); t != nil {
		t.stop()
		t.wait()
	}
}

// Restart throws away partial data and downloads again.
func (m *Manager) Restart(id int64) {
	m.halt(id)
	m.endShare(id)
	if d, ok := m.Get(id); ok && d.Kind == "torrent" {
		if d.Status == Done { // the finished files are real files of the user by now
			return
		}
		m.dropTorrent(d, func(int) bool { return true })
	}
	m.update(func() {
		if d := m.items[id]; d != nil && m.tasks[id] == nil {
			dropPart(d)
			d.Segments, d.Received, d.Total, d.Resumable, d.Probed, d.Elapsed = nil, 0, -1, false, false, 0
			d.Path, d.Note, d.Status = "", "", Paused
		}
	})
	m.Start(id)
}

// Refresh points a download at a new address for the same file and keeps its progress.
func (m *Manager) Refresh(id int64, link string) error {
	link, err := NormalizeURL(link)
	if err != nil {
		return err
	}
	if d, _ := m.Get(id); d.Kind == "torrent" {
		return errors.New("A torrent has no link to refresh")
	}
	m.halt(id)
	m.update(func() {
		if d := m.items[id]; d != nil {
			// a new address may use other validators; the size is still checked
			d.URL, d.ETag, d.Modified, d.Error = link, "", "", ""
		}
	})
	m.Start(id)
	return nil
}

func (m *Manager) SetLimit(id, limit int64) {
	m.update(func() {
		if d := m.items[id]; d != nil {
			d.Limit = max(0, limit)
			if t := m.tasks[id]; t != nil {
				t.setLimit(d.Limit)
			}
		}
	})
}

// Move shifts a waiting download earlier (-1) or later (+1) in its queue.
func (m *Manager) Move(id int64, by int) {
	m.update(func() {
		d := m.items[id]
		if d == nil {
			return
		}
		line := m.waiting(d.Queue)
		at := slices.Index(line, d)
		if to := at + by; at >= 0 && to >= 0 && to < len(line) {
			d.Order, line[to].Order = line[to].Order, d.Order
		}
	})
}

func (m *Manager) Remove(id int64, deleteFile bool) error {
	m.halt(id)
	m.endShare(id)
	var path string
	var gone Download
	m.update(func() {
		if d := m.items[id]; d != nil {
			dropPart(d)
			gone, path = *d, d.Path
			delete(m.items, id)
		}
	})
	if gone.Kind == "torrent" {
		if gone.Status != Done || deleteFile {
			m.dropTorrent(gone, func(int) bool { return true })
		} else {
			m.dropTorrent(gone, func(i int) bool { return !wanted(&gone, i) })
		}
		_ = os.Remove(m.torrentFile(magnetHash(gone.URL)))
		return nil
	}
	if deleteFile {
		for _, extra := range gone.Extras {
			_ = os.Remove(extra)
		}
	}
	if deleteFile && path != "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func dropPart(d *Download) {
	if name := filepath.Base(d.Part); strings.HasPrefix(name, ".downloop-") || strings.HasPrefix(name, oldPart) {
		_ = os.Remove(d.Part)
	}
	d.Part = ""
}

// Row is a download as the window shows it: no cookies or passwords, plus live numbers.
type Row struct {
	Download
	Speed   float64    `json:"speed"`
	Workers int        `json:"workers"`
	Lanes   [][4]int64 `json:"lanes"` // start, position, end, busy
}

func (m *Manager) Rows() []Row {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := make([]Row, 0, len(m.items))
	for _, d := range m.sorted() {
		r := Row{Download: *d, Lanes: [][4]int64{}}
		r.Segments, r.Files, r.Cookies, r.Password = nil, nil, "", ""
		if t := m.tasks[d.ID]; t != nil {
			r.Speed, r.Workers, r.Lanes = t.stats()
		} else {
			for _, s := range d.Segments {
				r.Lanes = append(r.Lanes, [4]int64{s[0], s[1], s[2], 0})
			}
		}
		rows = append(rows, r)
	}
	return rows
}

func (m *Manager) Queues() (out []Queue) {
	m.read(func() {
		for _, q := range m.queues {
			c := *q
			c.Days = slices.Clone(q.Days)
			out = append(out, c)
		}
	})
	return
}

// SetQueues saves edited queues. Downloads follow a renamed queue; those of a deleted one go to the first.
func (m *Manager) SetQueues(edited []Queue) error {
	seen := map[string]bool{}
	for i := range edited {
		q := &edited[i]
		q.Name = strings.TrimSpace(q.Name)
		if q.Name == "" || seen[q.Name] {
			return errors.New("Every queue needs its own name")
		}
		seen[q.Name] = true
		for _, at := range []string{q.Start, q.Stop} {
			if _, err := time.Parse("15:04", at); err != nil && at != "" {
				return errors.New("Times must look like 23:30")
			}
		}
		q.Concurrent = max(1, min(20, q.Concurrent))
	}
	if len(edited) == 0 {
		return errors.New("Keep at least one queue")
	}
	m.update(func() {
		moved := map[string]string{}
		next := make([]*Queue, len(edited))
		for i := range edited {
			q := edited[i]
			q.Running = false
			if old := m.queue(q.Was); old != nil {
				moved[q.Was] = q.Name
				q.Running, q.worked = old.Running, old.worked
			}
			q.Was = ""
			next[i] = &q
		}
		for _, d := range m.items {
			if d.Queue = moved[d.Queue]; d.Queue == "" {
				d.Queue = next[0].Name
			}
		}
		m.queues = next
	})
	return m.Save()
}

func (m *Manager) queue(name string) *Queue {
	for _, q := range m.queues {
		if q.Name == name {
			return q
		}
	}
	return nil
}

func (m *Manager) waiting(name string) []*Download {
	var line []*Download
	for _, d := range m.items {
		if d.Queue == name && d.Status == Queued && m.tasks[d.ID] == nil {
			line = append(line, d)
		}
	}
	sort.Slice(line, func(i, j int) bool { return line[i].Order < line[j].Order })
	return line
}

func (m *Manager) StartQueue(name string) {
	m.update(func() {
		if q := m.queue(name); q != nil && !q.Running {
			q.Running, q.worked = true, false
		}
	})
}

// StopQueue stops its downloads and puts them back in line.
func (m *Manager) StopQueue(name string) {
	var live []runner
	m.update(func() {
		if q := m.queue(name); q != nil {
			q.Running = false
		}
		for _, t := range m.tasks {
			if t.download().Queue == name {
				live = append(live, t)
			}
		}
	})
	for _, t := range live {
		t.stop()
	}
	for _, t := range live {
		t.wait()
		m.update(func() {
			if d := t.download(); d.Status == Paused {
				d.Status = Queued
			}
		})
	}
}

func (m *Manager) tick(now time.Time) {
	var starts []int64
	var finished []Queue
	var stops []string
	m.mu.Lock()
	clock := now.Format("15:04")
	if minute := now.Format("2006-01-02 15:04"); minute != m.minute {
		m.minute = minute
		for _, q := range m.queues {
			if !q.Scheduled {
				continue
			}
			if q.Start == clock && slices.Contains(q.Days, int(now.Weekday())) && !q.Running {
				q.Running, q.worked, m.dirty = true, false, true
			} else if q.Stop == clock && q.Running {
				stops = append(stops, q.Name)
			}
		}
	}
	for _, q := range m.queues {
		if !q.Running || slices.Contains(stops, q.Name) {
			continue
		}
		busy := 0
		for _, t := range m.tasks {
			if t.download().Queue == q.Name {
				busy++
			}
		}
		line := m.waiting(q.Name)
		for i := 0; i < len(line) && busy+i < q.Concurrent; i++ {
			starts = append(starts, line[i].ID)
			q.worked = true
		}
		if len(line) == 0 && busy == 0 {
			q.Running, m.dirty = false, true
			if q.worked {
				finished = append(finished, *q)
			}
		}
	}
	dirty := m.dirty
	m.mu.Unlock()
	for _, name := range stops {
		m.StopQueue(name)
	}
	for _, id := range starts {
		m.Start(id)
	}
	for _, q := range finished {
		go m.listener(Event{Name: "queue", Queue: q})
	}
	if dirty {
		_ = m.Save()
	}
}

func (m *Manager) Close() error {
	var live []runner
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil
	}
	m.closing = true
	for _, t := range m.tasks {
		live = append(live, t)
	}
	m.mu.Unlock()
	close(m.quit)
	m.ticker.Wait()
	for _, t := range live {
		t.stop()
	}
	m.endShares()
	for _, t := range live {
		t.wait()
	}
	return m.Save()
}
