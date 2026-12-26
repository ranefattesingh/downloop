package engine

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"lanehaul/internal/sys"
)

type rig struct {
	*testing.T
	s    *site
	m    *Manager
	dir  string
	evMu sync.Mutex
	ev   []string
}

func setup(t *testing.T) *rig {
	t.Parallel()
	r := &rig{T: t, s: newSite(t), dir: t.TempDir()}
	r.reopen()
	t.Cleanup(func() { r.m.Close() })
	return r
}

func (r *rig) reopen() {
	r.Helper()
	m, err := OpenManager(filepath.Join(r.dir, "home"), func(e Event) {
		r.evMu.Lock()
		r.ev = append(r.ev, e.Name)
		r.evMu.Unlock()
	})
	if err != nil {
		r.Fatal(err)
	}
	m.Configure(func(s *Settings) { s.Folder, s.ProxyMode = filepath.Join(r.dir, "dl"), "none" })
	r.m = m
}

func (r *rig) add(path string, opt ...Download) int64 {
	r.Helper()
	d := Download{}
	if len(opt) > 0 {
		d = opt[0]
	}
	if d.URL = path; !strings.Contains(path, "://") {
		d.URL = r.s.URL + path
	}
	id, err := r.m.Add(d, true)
	if err != nil {
		r.Fatal(err)
	}
	return id
}

func (r *rig) until(what string, f func() bool) {
	r.Helper()
	for end := time.Now().Add(30 * time.Second); !f(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			r.Fatalf("timed out: %s", what)
		}
	}
}

func (r *rig) wait(id int64, status string) Download {
	r.Helper()
	var d Download
	r.until(status, func() bool {
		d, _ = r.m.Get(id)
		if d.Status == Failed && status != Failed {
			r.Fatalf("failed: %s", d.Error)
		}
		return d.Status == status && r.m.task(id) == nil
	})
	return d
}

func (r *rig) got(id, n int64) {
	r.Helper()
	r.until("progress", func() bool { d, _ := r.m.Get(id); return d.Received > n })
}

func (r *rig) good(d Download) {
	r.Helper()
	b, err := os.ReadFile(d.Path)
	if err != nil || sum(b) != sum(data) {
		r.Fatalf("wrong content: %d bytes, %v", len(b), err)
	}
	filepath.Walk(filepath.Join(r.dir, "dl"), func(p string, _ os.FileInfo, _ error) error {
		if strings.Contains(p, ".lanehaul-") {
			r.Errorf("left behind: %s", p)
		}
		return nil
	})
}

func TestSegments(t *testing.T) {
	r := setup(t)
	r.s.set(func() { r.s.rate = 1_000_000 })
	r.good(r.wait(r.add("/file.bin"), Done))
	r.s.set(func() {
		if r.s.peak < 6 {
			t.Errorf("only %d connections", r.s.peak)
		}
	})
}

func TestUnknownSizeFetchedOnce(t *testing.T) {
	r := setup(t)
	d := r.wait(r.add("/chunked"), Done)
	r.good(d)
	if d.Filename != "naïve.dat" || len(r.s.hits()) != 1 {
		t.Error(d.Filename, len(r.s.hits()))
	}
}

func TestNoRanges(t *testing.T) {
	r := setup(t)
	d := r.wait(r.add("/plain"), Done)
	r.good(d)
	if d.Resumable {
		t.Error("must not claim to be resumable")
	}
}

func TestDroppedConnections(t *testing.T) {
	r := setup(t)
	r.s.set(func() { r.s.drops = 6 })
	r.good(r.wait(r.add("/file.bin"), Done))
}

func TestServerRefusesExtraConnections(t *testing.T) {
	r := setup(t)
	r.s.set(func() { r.s.rate = 3_000_000 })
	r.good(r.wait(r.add("/busy"), Done))
}

func TestPauseAndResumeInNewSession(t *testing.T) {
	r := setup(t)
	r.s.set(func() { r.s.rate = 300_000 })
	id := r.add("/file.bin")
	r.got(id, 1_000_000)
	began := time.Now()
	r.m.Pause(id)
	kept := r.wait(id, Paused).Received
	if time.Since(began) > 2*time.Second {
		t.Error("pausing was slow")
	}
	r.m.Close()
	r.reopen()
	if d, _ := r.m.Get(id); d.Received != kept || kept < 1_000_000 {
		t.Fatalf("kept %d, had %d", d.Received, kept)
	}
	r.s.set(func() { r.s.rate, r.s.log = 0, nil })
	r.m.Start(id)
	r.good(r.wait(id, Done))
	for _, h := range r.s.hits() {
		if h.h.Get("If-Range") == "" || h.h.Get("Range") == "bytes=0-" {
			t.Error("did not resume:", h.h)
		}
	}
}

func TestContinuesAtStart(t *testing.T) {
	r := setup(t)
	r.s.set(func() { r.s.rate = 300_000 })
	id := r.add("/file.bin")
	r.got(id, 500_000)
	r.m.Close()
	r.s.set(func() { r.s.rate = 0 })
	r.reopen()
	r.good(r.wait(id, Done))
}

func TestChangedFileIsNotMixed(t *testing.T) {
	r := setup(t)
	r.s.set(func() { r.s.rate = 300_000 })
	id := r.add("/file.bin")
	r.got(id, 500_000)
	r.m.Pause(id)
	r.wait(id, Paused)
	r.s.set(func() { r.s.etag = `"v2"` })
	r.m.Start(id)
	if d := r.wait(id, Failed); !strings.Contains(d.Error, "changed") {
		t.Fatal(d.Error)
	}
	r.s.set(func() { r.s.rate = 0 })
	r.m.Restart(id)
	r.good(r.wait(id, Done))
}

func TestRefreshKeepsProgress(t *testing.T) {
	r := setup(t)
	r.s.set(func() { r.s.rate = 300_000 })
	id := r.add("/file.bin")
	r.got(id, 1_000_000)
	r.m.Pause(id)
	r.wait(id, Paused)
	r.s.set(func() { r.s.log, r.s.rate = nil, 0 })
	if err := r.m.Refresh(id, r.s.URL+"/file.bin?token=new"); err != nil {
		t.Fatal(err)
	}
	r.good(r.wait(id, Done))
	for _, h := range r.s.hits() {
		if !strings.Contains(h.path, "token=new") || h.h.Get("Range") == "bytes=0-" {
			t.Error(h)
		}
	}
}

func TestErrorsAndLogin(t *testing.T) {
	r := setup(t)
	if d := r.wait(r.add("/missing"), Failed); !strings.Contains(d.Error, "404") {
		t.Error(d.Error)
	}
	id := r.add("/private")
	r.wait(id, Failed)
	r.m.Configure(func(s *Settings) { s.Logins = []Login{{"127.0.0.1", "ann", "pw"}} })
	r.m.Start(id)
	r.good(r.wait(id, Done))
}

func TestCredentialsStayOnTheirHost(t *testing.T) {
	r := setup(t)
	r.wait(r.add("/away", Download{Cookies: "s=1", User: "ann", Password: "pw"}), Done)
	for _, h := range r.s.hits() {
		if home := h.path == "/away"; (h.h.Get("Cookie") != "") != home || (h.h.Get("Authorization") != "") != home {
			t.Error(h)
		}
	}
	for _, row := range r.m.Rows() {
		if row.Cookies != "" || row.Password != "" {
			t.Error("secrets must not reach the window")
		}
	}
}

func TestChecksum(t *testing.T) {
	r := setup(t)
	r.wait(r.add("/file.bin", Download{Checksum: sum(data)}), Done)
	if d := r.wait(r.add("/file.bin", Download{Checksum: "sha256:" + strings.Repeat("0", 64)}), Failed); !strings.Contains(d.Error, "mismatch") {
		t.Error(d.Error)
	}
}

func TestLimit(t *testing.T) {
	r := setup(t)
	r.m.Configure(func(s *Settings) { s.Limit, s.LimitOn = 3_000_000, true })
	began := time.Now()
	r.good(r.wait(r.add("/file.bin"), Done))
	if s := time.Since(began).Seconds(); s < 1.6 || s > 4 {
		t.Errorf("took %.1f s, expected about 2", s)
	}
}

func TestSameNameAndRemove(t *testing.T) {
	r := setup(t)
	a, b := r.wait(r.add("/file.bin"), Done), r.wait(r.add("/file.bin"), Done)
	if a.Path == b.Path {
		t.Error("one file replaced the other")
	}
	r.s.set(func() { r.s.rate = 200_000 })
	id := r.add("/other.bin")
	r.got(id, 100_000)
	r.m.Remove(id, false)
	r.m.Remove(a.ID, true)
	r.m.Remove(b.ID, true)
	filepath.Walk(filepath.Join(r.dir, "dl"), func(p string, i os.FileInfo, _ error) error {
		if !i.IsDir() {
			t.Error("left behind", p)
		}
		return nil
	})
}

func TestQueueOrder(t *testing.T) {
	r := setup(t)
	r.s.set(func() { r.s.rate = 20_000_000 })
	var ids []int64
	for i := range 4 {
		id, _ := r.m.Add(Download{URL: r.s.URL + "/f" + strconv.Itoa(i), Connections: 1}, false)
		ids = append(ids, id)
	}
	a, _ := r.m.Get(ids[0])
	b, _ := r.m.Get(ids[1])
	if b.Order <= a.Order {
		t.Error("two downloads share a place")
	}
	r.m.Move(ids[3], -1)
	q := r.m.Queues()
	q[0].Concurrent, q[0].Was, q[1].Was = 1, q[0].Name, q[1].Name
	if err := r.m.SetQueues(q); err != nil {
		t.Fatal(err)
	}
	r.m.StartQueue("Main")
	order := ""
	for _, id := range ids {
		r.wait(id, Done)
	}
	for _, h := range r.s.hits() {
		order += h.path
	}
	if order != "/f0/f1/f3/f2" || r.s.peak != 1 {
		t.Error(order, r.s.peak)
	}
	r.until("queue event", func() bool {
		r.evMu.Lock()
		defer r.evMu.Unlock()
		return strings.Contains(strings.Join(r.ev, " "), "queue")
	})
}

func TestQueueRenameAndDelete(t *testing.T) {
	r := setup(t)
	id, _ := r.m.Add(Download{URL: "http://x/a", Queue: "Overnight"}, false)
	r.m.SetQueues([]Queue{{Name: "Main", Was: "Main"}, {Name: "Late", Was: "Overnight"}})
	if d, _ := r.m.Get(id); d.Queue != "Late" {
		t.Error(d.Queue)
	}
	r.m.SetQueues([]Queue{{Name: "Main", Was: "Main"}})
	if d, _ := r.m.Get(id); d.Queue != "Main" {
		t.Error(d.Queue)
	}
	if r.m.SetQueues([]Queue{{Name: "A"}, {Name: "A"}}) == nil {
		t.Error("two queues with one name")
	}
}

func TestSchedule(t *testing.T) {
	t.Parallel()
	s, dir := newSite(t), t.TempDir()
	s.rate = 100_000
	m, err := openManager(dir+"/home", nil, false) // the clock is driven by hand
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.Configure(func(c *Settings) { c.Folder, c.ProxyMode = dir+"/dl", "none" })
	m.SetQueues([]Queue{{Name: "Main"}, {Name: "Overnight", Was: "Overnight", Concurrent: 1, Scheduled: true, Start: "01:00", Stop: "02:00", Days: []int{1}}})
	id, _ := m.Add(Download{URL: s.URL + "/file.bin", Queue: "Overnight"}, false)
	at := func(day, hour int, want string) {
		t.Helper()
		m.tick(time.Date(2026, 12, day, hour, 0, 0, 0, time.Local))
		if d, _ := m.Get(id); d.Status != want {
			t.Fatalf("day %d %d:00 is %s, want %s", day, hour, d.Status, want)
		}
	}
	at(29, 1, Queued) // Tuesday is not chosen
	at(28, 1, Active) // Monday
	at(28, 2, Queued)
}

func TestDamagedStateIsKept(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	os.WriteFile(home+"/state.json", []byte("{oops"), 0o600)
	m, err := OpenManager(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	if kept, _ := filepath.Glob(home + "/state.json.damaged-*"); len(kept) != 1 {
		t.Error("the damaged file was lost")
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ url, key, value, want string }{
		{"http://x/a%20b.zip?q=1", "", "", "a b.zip"},
		{"http://x/", "Content-Disposition", `attachment; filename="../../etc/passwd"`, "passwd"},
		{"http://x/", "Content-Disposition", `attachment; filename=my file.zip`, "my file.zip"},
		{"http://x/", "Content-Disposition", `attachment; filename="résumé.pdf"`, "résumé.pdf"},
		{"http://x/", "Content-Disposition", `attachment; filename="C:\dir\con.txt"`, "_con.txt"},
		{"http://x/get", "Content-Type", "application/pdf", "get.pdf"},
		{"http://x.org/", "Content-Type", "text/html; charset=utf-8", "x.org.html"},
	} {
		if got := GuessName(c.url, http.Header{c.key: {c.value}}); got != c.want {
			t.Errorf("%v gives %q", c, got)
		}
	}
	if n := SafeName(strings.Repeat("é", 300) + ".zip"); len(n) > 200 || !strings.HasSuffix(n, "é.zip") {
		t.Error(n)
	}
	got, _ := ExpandPattern("[08-10].jpg")
	if !reflect.DeepEqual(got, []string{"08.jpg", "09.jpg", "10.jpg"}) {
		t.Error(got)
	}
	if got, _ = ExpandPattern("[a-c][1-4]"); len(got) != 12 {
		t.Error(got)
	}
	for _, bad := range []string{"[1-99999999]", "[5-1]", "[1-999][1-999]"} {
		if _, err := ExpandPattern(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
	if u, _ := NormalizeURL(" x.org/a b?q=c d#f "); u != "https://x.org/a%20b?q=c%20d" {
		t.Error(u)
	}
	for _, bad := range []string{"file:///etc/passwd", "javascript:alert(1)", "http://"} {
		if u, err := NormalizeURL(bad); err == nil && !strings.HasPrefix(u, "https://") {
			t.Error("accepted", bad, u)
		}
	}
}

func TestGrabber(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.routes = map[string][2]string{
		"/":           {`<a href="/a.pdf">x</a><a href="two.html">y</a><img src=i.png><a href="/secret/">s</a>`, "text/html"},
		"/two.html":   {`<a href="b.pdf">x</a><a href="/">home</a>`, "text/html"},
		"/secret/":    {`<a href="c.pdf">x</a>`, "text/html"},
		"/robots.txt": {"User-agent: *\nDisallow: /secret/", "text/plain"}}
	n, files := NewNet("none", "", "", time.Second*5, nil), []string{}
	run := func(o GrabOptions) string {
		files = nil
		o.Start = s.URL
		if _, err := n.Grab(t.Context(), o, func(f string) { files = append(files, strings.TrimPrefix(f, s.URL)) }, func(string, int, int) {}); err != nil {
			t.Fatal(err)
		}
		return strings.Join(files, " ")
	}
	if got := run(GrabOptions{Depth: 2, Exts: []string{"pdf"}, SameHost: true}); got != "/a.pdf /b.pdf" {
		t.Error(got)
	}
	if got := run(GrabOptions{}); got != "/a.pdf /i.png" {
		t.Error(got)
	}
}

func TestZipPreview(t *testing.T) {
	r := setup(t)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.CreateHeader(&zip.FileHeader{Name: "big.bin", Method: zip.Store})
	w.Write(data)
	w, _ = z.Create("notes/read me.txt")
	w.Write([]byte("hi"))
	z.Close()
	r.s.body = b.Bytes()
	id, _ := r.m.Add(Download{URL: r.s.URL + "/z.zip"}, false)
	list, err := r.m.ListZip(t.Context(), id)
	if err != nil || len(list) != 2 || list[1].Name != "notes/read me.txt" {
		t.Error(list, err)
	}
}

func TestFTP(t *testing.T) {
	r := setup(t)
	var seen sync.Map
	r.good(r.wait(r.add("ftp://"+ftpServer(t, &seen)+"/pub/file.bin", Download{Limit: 20_000_000}), Done))
	n := 0
	seen.Range(func(any, any) bool { n++; return true })
	if n < 3 {
		t.Error("only", n, "segments")
	}
}

func TestSocksProxy(t *testing.T) {
	r := setup(t)
	var seen sync.Map
	r.m.Configure(func(s *Settings) { s.ProxyMode, s.ProxyURL = "manual", "socks5://me:secret@"+socksServer(t, &seen) })
	u, _ := url.Parse(r.s.URL)
	r.good(r.wait(r.add("http://files.invalid:"+u.Port()+"/file.bin"), Done))
	if _, ok := seen.Load("me:secret@files.invalid"); !ok {
		t.Error("the proxy did not get the login and host name")
	}
}

func TestHTTPProxy(t *testing.T) {
	r := setup(t)
	var used sync.Map
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		used.Store(q.Header.Get("Proxy-Authorization"), true)
		r.s.ServeHTTP(w, q)
	}))
	defer proxy.Close()
	r.m.Configure(func(s *Settings) { s.ProxyMode, s.ProxyURL = "manual", strings.Replace(proxy.URL, "//", "//me:pw@", 1) })
	r.good(r.wait(r.add("http://files.invalid/file.bin"), Done))
	if _, ok := used.Load(basic("me", "pw")); !ok {
		t.Error("no proxy login")
	}
}

func TestVideo(t *testing.T) {
	ffmpeg := sys.FindTool("ffmpeg")
	if sys.FindTool("yt-dlp") == "" || ffmpeg == "" {
		t.Skip("needs yt-dlp and ffmpeg")
	}
	r := setup(t)
	web := t.TempDir()
	if out, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x240:d=6", "-f", "lavfi", "-i", "sine=d=6",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-g", "25", "-hls_time", "1", "-hls_list_size", "0", web+"/show.m3u8").CombinedOutput(); err != nil {
		t.Skipf("this ffmpeg cannot make the clip: %s", out)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(web)))
	defer srv.Close()
	info, err := r.m.Network().Formats(context.Background(), srv.URL+"/show.m3u8", "")
	if err != nil || len(info.Formats) == 0 {
		t.Fatal(info, err)
	}
	d := r.wait(r.add(srv.URL+"/show.m3u8", Download{Kind: "media", MediaFormat: info.Formats[0].ID, Filename: "My show 100%.mp4"}), Done)
	if d.Filename != "My show 100%.mp4" || d.Total < 10_000 {
		t.Error(d.Filename, d.Total)
	}
}
