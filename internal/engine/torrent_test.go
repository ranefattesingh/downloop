package engine

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"
)

func offline(c *torrent.ClientConfig) {
	c.NoDHT, c.DisableTrackers, c.NoDefaultPortForwarding, c.DisableIPv6 = true, true, true, true
	c.ListenHost = func(string) string { return "127.0.0.1" }
	c.Slogger = slog.New(slog.DiscardHandler)
}

func init() { swarmSetup = offline }

// seeder offers files and returns their magnet link, with its own address in it.
func seeder(t *testing.T, name string, files map[string][]byte, speed rate.Limit) (*torrent.Torrent, string) {
	t.Helper()
	dir := t.TempDir()
	info := metainfo.Info{PieceLength: 32 << 10, Name: name}
	for _, p := range []string{"big.mp4", "docs/small.txt", "docs/other.txt", "../escape.txt", "a:b.txt", "empty.txt"} {
		if b, ok := files[p]; ok {
			info.Files = append(info.Files, metainfo.FileInfo{Path: strings.Split(p, "/"), Length: int64(len(b))})
		}
	}
	flat := func(p []string) string {
		return strings.NewReplacer("/", "_", "..", "up", ":", "_").Replace(strings.Join(p, "/"))
	}
	for p, b := range files {
		if err := os.WriteFile(filepath.Join(dir, flat(strings.Split(p, "/"))), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var all bytes.Buffer
	for _, f := range info.Files {
		all.Write(files[strings.Join(f.Path, "/")])
	}
	var err error
	if info.Pieces, err = metainfo.GeneratePieces(&all, info.PieceLength, nil); err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{}
	if mi.InfoBytes, err = bencode.Marshal(info); err != nil {
		t.Fatal(err)
	}
	cfg := torrent.NewDefaultClientConfig()
	offline(cfg)
	cfg.ListenPort, cfg.Seed = 0, true
	if speed > 0 {
		cfg.UploadRateLimiter = rate.NewLimiter(speed, 64<<10)
	}
	cfg.DefaultStorage = storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: dir, PieceCompletion: storage.NewMapPieceCompletion(), KeepFileModes: true, DisableMmap: true,
		FilePathMaker: func(o storage.FilePathMakerOpts) string { return flat(o.File.BestPath()) }})
	c, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	tor, err := c.AddTorrent(&mi)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-tor.Complete().On():
	case <-time.After(20 * time.Second):
		t.Fatal("the other side is not ready")
	}
	hash := mi.HashInfoBytes()
	return tor, fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=%s&x.pe=127.0.0.1:%d", hash.HexString(), url.QueryEscape(name), c.LocalPort())
}

func tree(dir string) string {
	var out []string
	filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return strings.Join(out, " ")
}

var parcel = map[string][]byte{"big.mp4": data[:1_500_000], "docs/small.txt": []byte("small"), "docs/other.txt": bytes.Repeat([]byte("other"), 9000),
	"../escape.txt": []byte("out"), "a:b.txt": []byte("colon"), "empty.txt": {}}

func TestTorrent(t *testing.T) {
	r := setup(t)
	_, link := seeder(t, "Parcel", parcel, 0)
	mine := filepath.Join(r.dir, "dl", "Video", "Parcel", "big.mp4")
	os.MkdirAll(filepath.Dir(mine), 0o755)
	os.WriteFile(mine, []byte("precious"), 0o644)

	info, err := r.m.ReadTorrent(t.Context(), Request{URL: link})
	if err != nil || len(info.Files) != 6 || info.Name != "Parcel" || info.Known {
		t.Fatal(info, err)
	}
	d := r.wait(r.add(link), Done)
	if b, _ := os.ReadFile(mine); string(b) != "precious" {
		t.Fatal("a file of the user was overwritten")
	}
	if d.Filename != "Parcel (1)" || d.Category != "Video" || d.Received != d.Total || d.Sharing {
		t.Errorf("%+v", d)
	}
	if got := tree(d.Path); got != "a_b.txt big.mp4 docs/other.txt docs/small.txt download/escape.txt empty.txt" {
		t.Error(got)
	}
	if b, _ := os.ReadFile(filepath.Join(d.Path, "big.mp4")); !bytes.Equal(b, parcel["big.mp4"]) {
		t.Error("wrong content")
	}
	if _, err := r.m.Add(Download{URL: strings.ToUpper(link[:7]) + link[7:] + "&tr=http://x"}, false); err == nil {
		t.Error("the same torrent was added twice")
	}
	other := filepath.Join(d.Path, "mine.txt")
	os.WriteFile(other, []byte("mine"), 0o644)
	if err := r.m.Remove(d.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := tree(filepath.Join(r.dir, "dl")); got != "Video/Parcel/big.mp4 Video/Parcel (1)/mine.txt" {
		t.Error("after deleting:", got)
	}
	if got := tree(filepath.Join(r.dir, "home", "torrents")); got != "" {
		t.Error("left behind:", got)
	}
}

func TestTorrentChosenFiles(t *testing.T) {
	r := setup(t)
	_, link := seeder(t, "Parcel", parcel, 0)
	d := r.wait(r.add(link, Download{Files: []int{1}}), Done) // shares its only piece with its neighbours
	if got := tree(d.Path); got != "docs/small.txt" || d.Total != 5 || d.Category != "Documents" {
		t.Error(got, d.Total, d.Category)
	}
}

func TestTorrentPauseAndRemove(t *testing.T) {
	r := setup(t)
	from, link := seeder(t, "Slow", parcel, 600_000)
	id := r.add(link)
	r.got(id, 500_000)
	r.m.Pause(id)
	kept := r.wait(id, Paused).Received
	r.m.Close()
	sent := from.Stats().BytesWrittenData
	r.reopen()
	r.m.Start(id)
	d := r.wait(id, Done)
	after := from.Stats().BytesWrittenData
	if again := after.Int64() - sent.Int64(); again > d.Total-kept+400_000 {
		t.Errorf("had %d of %d, yet %d came again", kept, d.Total, again)
	}
	if b, _ := os.ReadFile(filepath.Join(d.Path, "big.mp4")); !bytes.Equal(b, parcel["big.mp4"]) {
		t.Error("wrong content")
	}

	_, link = seeder(t, "Gone", map[string][]byte{"big.mp4": data[1_500_000:3_000_000]}, 300_000)
	id = r.add(link)
	r.got(id, 200_000)
	r.m.Remove(id, false)
	if got := tree(filepath.Join(r.dir, "dl")); strings.Contains(got, "Gone") {
		t.Error("left behind:", got)
	}
}

func TestTorrentSharing(t *testing.T) {
	r := setup(t)
	r.m.Configure(func(s *Settings) { s.Share, s.ShareRatio = true, 0.5 })
	first, link := seeder(t, "Shared", map[string][]byte{"big.mp4": data[:900_000]}, 0)
	d := r.wait(r.add(link), Done)
	var port int
	r.until("sharing", func() bool {
		r.m.swarm.mu.Lock()
		defer r.m.swarm.mu.Unlock()
		if c := r.m.swarm.client; c != nil && len(c.Torrents()) == 1 && c.Torrents()[0].Complete().Bool() {
			port = c.LocalPort()
		}
		return port > 0
	})
	first.Drop() // or the second would get parts from it as well
	two := setupMore(t)
	peer := link[:strings.Index(link, "&x.pe")] + fmt.Sprintf("&x.pe=127.0.0.1:%d", port)
	if got := two.wait(two.add(peer), Done); got.Total != 900_000 {
		t.Error(got.Total)
	}
	r.until("the ratio", func() bool { x, _ := r.m.Get(d.ID); return !x.Sharing && strings.HasPrefix(x.Note, "shared, ratio 1") })
	r.until("the client to close", func() bool {
		r.m.swarm.mu.Lock()
		defer r.m.swarm.mu.Unlock()
		return r.m.swarm.client == nil && len(r.m.swarm.shares) == 0
	})
	if !exists(filepath.Join(d.Path, "big.mp4")) {
		t.Error("sharing took the file away")
	}
}

func setupMore(t *testing.T) *rig {
	r := &rig{T: t, dir: t.TempDir()}
	r.reopen()
	t.Cleanup(func() { r.m.Close() })
	return r
}

func TestTorrentKeepsToItsFolders(t *testing.T) {
	r := setup(t)
	_, link := seeder(t, "One", map[string][]byte{"big.mp4": data[:90_000]}, 0)
	r.wait(r.add(link), Done)
	if all, _ := filepath.Glob(".torrent*"); len(all) > 0 {
		t.Error("written to the current folder:", all)
	}
}

func TestTorrentLinks(t *testing.T) {
	r := setup(t)
	tor, link := seeder(t, "Parcel", parcel, 0)
	mi := tor.Metainfo()
	var file bytes.Buffer
	mi.Write(&file)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Cookie") != "s=1" {
			w.WriteHeader(403)
			return
		}
		w.Write(file.Bytes())
	}))
	defer web.Close()
	info, err := r.m.ReadTorrent(t.Context(), Request{URL: web.URL + "/x.torrent", Cookies: "s=1"})
	if err != nil || len(info.Files) != 6 || magnetHash(info.URL) != magnetHash(link) {
		t.Fatal(info, err)
	}
	if _, err := SaveTorrent(t.TempDir(), []byte("<html>")); err == nil {
		t.Error("a web page is not a torrent")
	}
	r.m.Configure(func(s *Settings) { s.ProxyMode, s.ProxyURL = "manual", "socks5://127.0.0.1:9" })
	if d := r.wait(r.add(link), Failed); !strings.Contains(d.Error, "proxy") {
		t.Error(d.Error)
	}
	for l, want := range map[string]bool{link: true, "https://x.org/a.TORRENT?k=1": true, "https://x.org/a.zip": false, "magnet:": false} {
		if TorrentLink(l) != want {
			t.Error(l)
		}
	}
	if _, err := CleanLink("magnet:?dn=nothing"); err == nil {
		t.Error("a magnet link without a hash was accepted")
	}
	if got := FindLinks("take " + link + ", now"); len(got) != 1 || got[0] != link {
		t.Error(got)
	}
}

func TestPickSubs(t *testing.T) {
	t.Parallel()
	name := []ytTrack{{Name: "x"}}
	info := &ytInfo{Subtitles: map[string][]ytTrack{"en-GB": name, "fr": name, "live_chat": name},
		Captions: map[string][]ytTrack{"en": name, "hi": name, "hi-orig": name, "de": name}}
	codes, missing := info.pickSubs("en, fr hi;xx", true)
	if got := strings.Join(codes, " "); got != "en-GB fr hi-orig" || strings.Join(missing, "") != "xx" {
		t.Error(got, missing)
	}
	if codes, missing = info.pickSubs("de", false); codes != nil || len(missing) != 1 {
		t.Error(codes, missing)
	}
	if tr := info.tracks(); len(tr) != 3 || tr[0].Code != "en-GB" || !tr[2].Auto {
		t.Error(tr)
	}
}
