package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"downloop/internal/api"
	"downloop/internal/engine"
	"downloop/internal/sys"
)

// Request is something the window should do: open a dialog for a link, or offer to turn off the computer.
type Request struct {
	Action  string      `json:"action"`
	Payload api.Payload `json:"payload"`
}

// App is what the window can call. Its exported methods are the whole interface to the page.
type App struct {
	home, extension, problem string
	m                        *engine.Manager
	app                      *application.App
	win                      application.Window
	notes                    *notifications.NotificationService
	quitting                 atomic.Bool

	mu       sync.Mutex
	requests []Request
	grab     GrabState
	stopGrab context.CancelFunc
	stopRead context.CancelFunc
	lastClip string
	clipNew  bool // the next text was there before we looked
}

type GrabState struct {
	Running bool     `json:"running"`
	Status  string   `json:"status"`
	Files   []string `json:"files"`
}

type State struct {
	Rows     []engine.Row    `json:"rows"`
	Queues   []engine.Queue  `json:"queues"`
	Settings engine.Settings `json:"settings"`
	Requests []Request       `json:"requests"`
	Problem  string          `json:"problem"`
	Version  string          `json:"version"`
}

// special links get a dialog of their own instead of the one for files.
func special(link string) bool { return engine.MediaLink(link) != "" || engine.TorrentLink(link) }

func (a *App) push(r Request) {
	if r.Action == "add" && special(r.Payload.URL) {
		r.Action = "media"
	}
	a.mu.Lock()
	a.requests = append(a.requests, r)
	a.mu.Unlock()
}

func (a *App) front() {
	if a.win != nil {
		a.win.Show()
		a.win.UnMinimise()
		a.win.Focus()
	}
}

// State is polled by the window. Taking the requests clears them.
func (a *App) State() State {
	a.mu.Lock()
	reqs := a.requests
	a.requests = nil
	a.mu.Unlock()
	if reqs == nil {
		reqs = []Request{}
	}
	s := a.m.Settings()
	for i := range s.Logins { // only the settings dialog gets the passwords
		s.Logins[i].Password = ""
	}
	return State{a.m.Rows(), a.m.Queues(), s, reqs, a.problem, version}
}

func (a *App) Settings() engine.Settings { return a.m.Settings() }

func (a *App) SaveSettings(s engine.Settings) error {
	was := a.m.Settings().Autostart
	a.m.Configure(func(c *engine.Settings) { *c = s })
	if s.Autostart != was {
		return a.autostart(s.Autostart)
	}
	return nil
}

func (a *App) autostart(on bool) error {
	if !on {
		return a.app.Autostart.Disable()
	}
	return a.app.Autostart.EnableWithOptions(application.AutostartOptions{Identifier: "downloop", Arguments: []string{"-hidden"}})
}

func (a *App) SetLimitOn(on bool) { a.m.Configure(func(s *engine.Settings) { s.LimitOn = on }) }

func (a *App) SaveQueues(q []engine.Queue) error { return a.m.SetQueues(q) }

type Pairing struct {
	Token  string `json:"token"`
	Folder string `json:"folder"`
	YtDlp  bool   `json:"ytDlp"`
}

func (a *App) Pairing() (Pairing, error) {
	t, err := api.Token(a.home)
	return Pairing{t, a.extension, sys.FindTool("yt-dlp") != ""}, err
}

type ProbeResult struct {
	engine.Probe
	Category string `json:"category"`
	Folder   string `json:"folder"`
	Known    bool   `json:"known"`
}

func (a *App) Probe(ctx context.Context, d engine.Download) (*ProbeResult, error) {
	link, err := engine.NormalizeURL(d.URL)
	if err != nil {
		return nil, err
	}
	p, err := a.m.Network().Probe(ctx, engine.Request{URL: link, Referer: d.Referer, Cookies: d.Cookies,
		Agent: d.Agent, User: d.User, Password: d.Password})
	if err != nil {
		return nil, err
	}
	c := a.Place(p.Name)
	return &ProbeResult{*p, c.Category, c.Folder, a.m.Has(link)}, nil
}

type Place struct {
	Category string `json:"category"`
	Folder   string `json:"folder"`
}

// Place tells where a file of that name would go.
func (a *App) Place(name string) Place {
	c := engine.Categorize(name, a.m.Settings().Categories)
	return Place{c, a.m.FolderFor(c)}
}

func (a *App) FolderFor(category string) string { return a.m.FolderFor(category) }

func (a *App) Add(d engine.Download, start bool) (int64, error) { return a.m.Add(d, start) }

type Added struct {
	Count   int    `json:"count"`
	Problem string `json:"problem"`
}

// AddMany puts links in a queue. A playlist among them is added as its videos.
func (a *App) AddMany(ctx context.Context, links []string, d engine.Download, start bool) Added {
	var out Added
	for _, l := range links {
		if engine.MediaLink(l) == engine.ManyVideos {
			p, err := a.m.Network().Playlist(ctx, l, d.Referer)
			if err == nil {
				in := d
				in.Folder = a.m.PlaylistFolder(p.Title, "")
				var n int
				n, err = a.m.AddPlaylist(p.Items, in, len(fmt.Sprint(len(p.Items))))
				out.Count += n
			}
			if err != nil {
				out.Problem += l + ": " + err.Error() + "\n"
			}
			continue
		}
		d.URL = l
		if engine.TorrentLink(l) {
			magnet, err := a.magnet(ctx, l, d)
			if err != nil {
				out.Problem += l + ": " + err.Error() + "\n"
				continue
			}
			d.URL = magnet
		}
		if _, err := a.m.Add(d, false); err == nil {
			out.Count++
		}
	}
	if start && out.Count > 0 {
		a.m.StartQueue(d.Queue)
	}
	return out
}

// MediaKind is "video", "playlist", "both", "torrent" or "", by the look of the link.
func (a *App) MediaKind(link string) string {
	if engine.TorrentLink(link) {
		return "torrent"
	}
	if l, err := engine.NormalizeURL(link); err == nil {
		return engine.MediaLink(l)
	}
	return ""
}

func (a *App) Playlist(ctx context.Context, link, referer string) (*engine.Playlist, error) {
	link, err := engine.NormalizeURL(link)
	if err != nil {
		return nil, err
	}
	p, err := a.m.Network().Playlist(ctx, link, referer)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, r := range a.m.Rows() {
		have[r.URL] = true
	}
	for i := range p.Items {
		p.Items[i].Known = have[p.Items[i].URL]
	}
	return p, nil
}

func (a *App) PlaylistFolder(title, quality string) string { return a.m.PlaylistFolder(title, quality) }

func (a *App) AddPlaylist(items []engine.PlaylistItem, d engine.Download, width int, start bool) (int, error) {
	n, err := a.m.AddPlaylist(items, d, width)
	if start && n > 0 {
		a.m.StartQueue(d.Queue)
	}
	return n, err
}

// magnet turns the address of a .torrent file into a magnet link; the file itself is kept.
func (a *App) magnet(ctx context.Context, link string, d engine.Download) (string, error) {
	if link, err := engine.CleanLink(link); err != nil || strings.HasPrefix(strings.ToLower(link), "magnet:") {
		return link, err
	}
	t, err := a.m.ReadTorrent(ctx, engine.Request{URL: link, Referer: d.Referer, Cookies: d.Cookies, Agent: d.Agent})
	if err != nil {
		return "", err
	}
	return t.URL, nil
}

// Torrent lists the files in a torrent. For a magnet link that can take minutes; StopTorrent ends it.
func (a *App) Torrent(ctx context.Context, d engine.Download) (*engine.TorrentInfo, error) {
	a.StopTorrent()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.mu.Lock()
	a.stopRead = cancel
	a.mu.Unlock()
	return a.m.ReadTorrent(ctx, engine.Request{URL: d.URL, Referer: d.Referer, Cookies: d.Cookies, Agent: d.Agent})
}

func (a *App) StopTorrent() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopRead != nil {
		a.stopRead()
		a.stopRead = nil
	}
}

// TorrentData takes the contents of a .torrent file that was dropped on the window.
func (a *App) TorrentData(raw []byte) (string, error) { return engine.SaveTorrent(a.home, raw) }

// PickTorrent lets the user choose a .torrent file. The answer is its magnet link, or "" when they cancel.
func (a *App) PickTorrent() (string, error) {
	path, err := a.app.Dialog.OpenFile().SetTitle("Open a torrent file").AddFilter("Torrent files", "*.torrent").AttachToWindow(a.win).PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return engine.SaveTorrent(a.home, raw)
}

func (a *App) Expand(text string) ([]string, error) {
	out, seen := []string{}, map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		links, err := engine.ExpandPattern(line)
		if err != nil {
			return out, err
		}
		for _, l := range links {
			if l, err = engine.CleanLink(l); err != nil {
				return out, err
			}
			if !seen[l] {
				seen[l] = true
				out = append(out, l)
			}
		}
	}
	return out, nil
}

func (a *App) FindLinks(text string) []string { return engine.FindLinks(text) }

// Act runs a simple command on some downloads.
func (a *App) Act(what string, ids []int64) error {
	for _, id := range ids {
		d, ok := a.m.Get(id)
		if !ok {
			continue
		}
		switch what {
		case "start":
			a.m.Start(id)
		case "pause":
			a.m.Pause(id)
		case "restart":
			a.m.Restart(id)
		case "enqueue":
			a.m.Enqueue(id, d.Queue)
		case "earlier":
			a.m.Move(id, -1)
		case "later":
			a.m.Move(id, 1)
		case "unshare":
			a.m.StopSharing(id)
		case "open":
			return sys.Open(d.Path)
		case "folder":
			if d.Path != "" {
				return sys.Reveal(d.Path)
			}
			return sys.Open(d.Folder)
		default:
			return errors.New("Unknown command")
		}
	}
	return nil
}

func (a *App) Remove(ids []int64, files bool) error {
	var errs []error
	for _, id := range ids {
		errs = append(errs, a.m.Remove(id, files))
	}
	return errors.Join(errs...)
}

func (a *App) ClearFinished() {
	for _, r := range a.m.Rows() {
		if r.Status == engine.Done {
			_ = a.m.Remove(r.ID, false)
		}
	}
}

func (a *App) Refresh(id int64, link string) error { return a.m.Refresh(id, link) }
func (a *App) SetLimit(id, limit int64)            { a.m.SetLimit(id, limit) }

func (a *App) RunQueue(name string, on bool) {
	if on {
		a.m.StartQueue(name)
	} else {
		a.m.StopQueue(name)
	}
}

func (a *App) Formats(ctx context.Context, link, referer string) (*engine.MediaInfo, error) {
	link, err := engine.NormalizeURL(link)
	if err != nil {
		return nil, err
	}
	return a.m.Network().Formats(ctx, link, referer)
}

func (a *App) Zip(ctx context.Context, id int64) ([]engine.ZipEntry, error) {
	return a.m.ListZip(ctx, id)
}

func (a *App) StartGrab(o engine.GrabOptions) error {
	if _, err := engine.NormalizeURL(o.Start); err != nil {
		return err
	}
	a.StopGrab()
	ctx, cancel := context.WithCancel(context.Background())
	g := &GrabState{Running: true, Status: "Reading the first page…", Files: []string{}}
	a.mu.Lock()
	a.stopGrab, a.grab = cancel, *g
	a.mu.Unlock()
	put := func(f func(*GrabState)) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if ctx.Err() == nil || !a.grab.Running {
			f(&a.grab)
		}
	}
	go func() {
		n, err := a.m.Network().Grab(ctx, o,
			func(link string) { put(func(g *GrabState) { g.Files = append(g.Files, link) }) },
			func(link string, read, left int) {
				put(func(g *GrabState) { g.Status = fmt.Sprintf("Page %d, %d waiting: %s", read+1, left, link) })
			})
		if ctx.Err() != nil {
			return
		}
		put(func(g *GrabState) {
			g.Running, g.Status = false, fmt.Sprintf("Found %d files", n)
			if err != nil {
				g.Status = err.Error()
			}
		})
	}()
	return nil
}

func (a *App) StopGrab() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopGrab != nil {
		a.stopGrab()
		a.stopGrab = nil
	}
	if a.grab.Running {
		a.grab.Running, a.grab.Status = false, fmt.Sprintf("Stopped. Found %d files", len(a.grab.Files))
	}
}

func (a *App) Grab() GrabState {
	a.mu.Lock()
	defer a.mu.Unlock()
	g := a.grab
	g.Files = append([]string{}, g.Files...)
	return g
}

func (a *App) PickFolder(start string) (string, error) {
	return a.app.Dialog.OpenFile().CanChooseDirectories(true).CanChooseFiles(false).CanCreateDirectories(true).
		SetTitle("Choose a folder").SetDirectory(start).AttachToWindow(a.win).PromptForSingleSelection()
}

// OpenList reads the links out of a text or HTML file the user picks.
func (a *App) OpenList() ([]string, error) {
	path, err := a.app.Dialog.OpenFile().SetTitle("Open a list of links").AttachToWindow(a.win).PromptForSingleSelection()
	if err != nil || path == "" {
		return []string{}, err
	}
	raw, err := os.ReadFile(path)
	return engine.FindLinks(string(raw)), err
}

func (a *App) Export(ids []int64) error {
	path, err := a.app.Dialog.SaveFile().SetFilename("links.txt").AttachToWindow(a.win).PromptForSingleSelection()
	if err != nil || path == "" {
		return err
	}
	var b strings.Builder
	for _, r := range a.m.Rows() {
		if len(ids) == 0 || slices.Contains(ids, r.ID) {
			b.WriteString(r.URL + "\n")
		}
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func (a *App) Copy(text string) {
	a.mu.Lock()
	a.lastClip = text // do not offer our own copy back
	a.mu.Unlock()
	a.app.Clipboard.SetText(text)
}

func (a *App) Quit() {
	a.quitting.Store(true)
	a.app.Quit()
}

// Finish carries out what a queue was set to do, after the window's countdown.
func (a *App) Finish(what string) error {
	switch what {
	case "suspend":
		return sys.Suspend()
	case "shutdown":
		if err := a.m.Close(); err != nil {
			return err
		}
		if err := sys.PowerOff(); err != nil {
			return err
		}
	case "quit":
	default:
		return errors.New("Unknown action")
	}
	a.Quit()
	return nil
}

func (a *App) event(e engine.Event) {
	if e.Name == "queue" {
		switch q := e.Queue; q.OnFinish {
		case "command":
			if q.Command != "" {
				var c *exec.Cmd = sys.Shell(q.Command)
				if c.Start() == nil {
					_ = c.Wait()
				}
			}
		case "quit", "suspend", "shutdown":
			a.push(Request{Action: q.OnFinish})
			a.front()
		}
		return
	}
	if a.notes == nil || !a.m.Settings().Notify {
		return
	}
	head, body := "Download finished", e.Download.Filename
	if e.Name == "error" {
		head = "Download failed"
		if body == "" {
			body = e.Download.URL
		}
		body += "\n" + e.Download.Error
	}
	_ = a.notes.SendNotification(notifications.NotificationOptions{ID: fmt.Sprintf("downloop-%d", e.Download.ID), Title: head, Body: body})
}

func (a *App) ping() map[string]any {
	s := a.m.Settings()
	exts := []string{}
	for _, c := range s.Categories {
		exts = append(exts, strings.Fields(strings.ToLower(c.Exts))...)
	}
	exts = append(exts, "torrent")
	return map[string]any{"app": "Downloop", "version": version, "exts": exts, "min_kb": s.CaptureMinKB}
}

func cleanLinks(links []string, most int) []string {
	out := []string{}
	for _, l := range links[:min(len(links), most)] {
		if l, err := engine.CleanLink(l); err == nil {
			out = append(out, l)
		}
	}
	return out
}

// request handles the browser extension and a second `downloop` command.
func (a *App) request(action string, p api.Payload) (err error) {
	switch action {
	case "add", "media":
		if p.URL, err = engine.CleanLink(p.URL); err != nil {
			return err
		}
		p.Streams = cleanLinks(p.Streams, 20)
	case "batch":
		p.URLs = cleanLinks(p.URLs, 5000)
	}
	if action == "add" && !special(p.URL) && !a.m.Settings().AskBrowser {
		_, err = a.m.Add(engine.Download{URL: p.URL, Filename: p.Filename, Referer: p.Referer, Cookies: p.Cookies, Agent: p.Agent}, true)
		return err
	}
	if action != "show" {
		a.push(Request{action, p})
	}
	a.front()
	return nil
}

// background starts notifications and watches the clipboard when that is switched on.
func (a *App) background(ctx context.Context) {
	if err := a.notes.ServiceStartup(ctx, application.ServiceOptions{}); err != nil {
		a.notes = nil // for example a Mac program started outside its app bundle
	} else if ok, err := a.notes.RequestNotificationAuthorization(); err != nil || !ok {
		a.notes = nil
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var stop context.CancelFunc
	var poll atomic.Bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		on := a.m.Settings().Clipboard
		switch {
		case !on && stop != nil:
			stop()
			stop = nil
		case on && stop == nil:
			stop = a.watch(ctx, &poll)
		case on && poll.Load():
			if text, ok := a.app.Clipboard.Text(); ok {
				a.copied(text)
			}
		}
	}
}

// watch has the system report every copy, or sets poll where only the window can look.
func (a *App) watch(ctx context.Context, poll *atomic.Bool) context.CancelFunc {
	ctx, stop := context.WithCancel(ctx)
	a.mu.Lock()
	a.clipNew = true
	a.mu.Unlock()
	poll.Store(false)
	go func() {
		if sys.WatchClipboard(ctx, a.copied) != nil {
			poll.Store(true)
		}
	}()
	return stop
}

// copied offers the links in a text that someone just copied: files of a known type and video pages.
func (a *App) copied(text string) {
	a.mu.Lock()
	skip := a.clipNew || text == a.lastClip || len(text) > 100_000
	a.clipNew, a.lastClip = false, text
	a.mu.Unlock()
	if skip || !a.m.Settings().Clipboard {
		return
	}
	var links []string
	cats := a.m.Settings().Categories
	for _, l := range engine.FindLinks(text) {
		if !a.m.Has(l) && (special(l) || engine.Categorize(engine.GuessName(l, nil), cats) != "Other") {
			links = append(links, l)
		}
	}
	switch len(links) {
	case 0:
		return
	case 1:
		a.push(Request{"add", api.Payload{URL: links[0]}})
	default:
		a.push(Request{"batch", api.Payload{URLs: links}})
	}
	a.front()
}
