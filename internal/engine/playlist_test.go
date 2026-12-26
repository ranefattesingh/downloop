package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"downloop/internal/sys"
)

func TestMediaLink(t *testing.T) {
	for link, want := range map[string]string{
		"https://www.youtube.com/watch?v=abc":                 OneVideo,
		"https://m.youtube.com/watch?v=abc&t=3":               OneVideo,
		"https://youtu.be/abc?si=x":                           OneVideo,
		"https://www.youtube.com/shorts/abc":                  OneVideo,
		"https://www.youtube.com/watch?v=abc&list=PL1":        VideoInAList,
		"https://youtu.be/abc?list=PL1":                       VideoInAList,
		"https://www.youtube.com/watch?v=abc&list=RDabc":      OneVideo,
		"https://www.youtube.com/playlist?list=PL1":           ManyVideos,
		"https://music.youtube.com/playlist?list=PL1":         ManyVideos,
		"https://www.youtube.com/@someone":                    ManyVideos,
		"https://vimeo.com/12345":                             OneVideo,
		"https://www.youtube.com/":                            "",
		"https://www.youtube.com/feed/history":                "",
		"https://youtu.be/":                                   "",
		"https://example.org/watch?v=abc":                     "",
		"https://youtube.com.example.org/watch?v=abc":         "",
		"https://example.org/?u=https://youtube.com/watch?v=": "",
		"ftp://www.youtube.com/watch?v=abc":                   "",
	} {
		if got := MediaLink(link); got != want {
			t.Errorf("%s: %q, want %q", link, got, want)
		}
	}
}

func TestQuality(t *testing.T) {
	for _, c := range []struct {
		f    string
		join bool
		want string
	}{{"", true, "bv*+ba/b/bv*+ba/b"}, {"q:720", true, "bv*[height<=?720]+ba/b[height<=?720]/bv*+ba/b"},
		{"q:720", false, "b[height<=?720]/b"}, {"q:sound", false, "ba[ext=m4a]/ba/b"}, {"137+140", true, "137+140"}} {
		if got := qualityFormat(c.f, c.join); got != c.want {
			t.Errorf("%q: %s", c.f, got)
		}
	}
}

func TestAddPlaylist(t *testing.T) {
	r := setup(t)
	items := []PlaylistItem{{Number: 1, Title: "AC/DC", URL: "https://example.org/1"}, {Number: 2, Title: "Same", URL: "https://example.org/2"},
		{Number: 12, Title: "same", URL: "https://example.org/3"}}
	for _, c := range []struct {
		width int
		want  string
	}{{2, "01 AC-DC.m4a|02 Same.m4a|12 same.m4a"}, {0, "AC-DC.m4a|Same.m4a|(2) same.m4a"}} {
		before := len(r.m.Rows())
		if n, err := r.m.AddPlaylist(items, Download{MediaFormat: "q:sound", Queue: "Overnight"}, c.width); n != 3 || err != nil {
			t.Fatal(n, err)
		}
		var names []string
		var last int64
		for _, d := range r.m.Rows()[before:] {
			names = append(names, d.Filename)
			if d.Kind != "media" || d.Category != "Music" || d.Queue != "Overnight" || d.Status != Queued || d.Order <= last {
				t.Errorf("%+v", d)
			}
			last = d.Order
		}
		if got := strings.Join(names, "|"); got != c.want {
			t.Error(got)
		}
	}
	if p := r.m.PlaylistFolder("../a/b", "q:720"); filepath.Base(p) != "-a-b" || filepath.Base(filepath.Dir(p)) != "Video" {
		t.Error(p)
	}
}

// The real yt-dlp reads a podcast feed as a playlist, and each entry is then downloaded.
func TestPlaylistWithRealTool(t *testing.T) {
	ffmpeg := sys.FindTool("ffmpeg")
	if sys.FindTool("yt-dlp") == "" || ffmpeg == "" {
		t.Skip("needs yt-dlp and ffmpeg")
	}
	r := setup(t)
	web := t.TempDir()
	if out, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=s=320x240:d=2", "-c:v", "libx264", "-pix_fmt", "yuv420p", web+"/a.mp4").CombinedOutput(); err != nil {
		t.Skipf("this ffmpeg cannot make the clip: %s", out)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(web)))
	defer srv.Close()
	feed := `<?xml version="1.0"?><rss version="2.0"><channel><title>My talks</title>`
	for _, n := range []string{"One", "Two"} {
		feed += `<item><title>` + n + `</title><link>` + srv.URL + `/a.mp4?` + n + `</link></item>`
	}
	if err := os.WriteFile(web+"/feed.xml", []byte(feed+`</channel></rss>`), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := r.m.Network().Playlist(t.Context(), srv.URL+"/feed.xml", "")
	if err != nil || p.Title != "My talks" || len(p.Items) != 2 || p.Items[1].Title != "Two" {
		t.Fatal(p, err)
	}
	if _, err := r.m.AddPlaylist(p.Items, Download{MediaFormat: "q:480", Folder: r.m.PlaylistFolder(p.Title, "q:480")}, 1); err != nil {
		t.Fatal(err)
	}
	r.m.StartQueue("Main")
	for _, d := range r.m.Rows() {
		if d = (Row{Download: r.wait(d.ID, Done)}); d.Total < 1000 || filepath.Base(filepath.Dir(d.Path)) != "My talks" {
			t.Error(d.Path, d.Total)
		}
	}
	if _, err := r.m.Network().Playlist(t.Context(), srv.URL+"/a.mp4", ""); err == nil {
		t.Error("a single video is not a playlist")
	}
}

// Sites add dubbed sound, sometimes at a higher rate than the original.
func TestOriginalSound(t *testing.T) {
	var info ytInfo
	if err := json.Unmarshal([]byte(`{"title":"x","duration":10,"formats":[
		{"format_id":"18","ext":"mp4","height":360,"vcodec":"h264","acodec":"aac","tbr":900,"language":"ar","language_preference":-1},
		{"format_id":"134","ext":"mp4","height":360,"vcodec":"h264","acodec":"none","tbr":300,"language_preference":null},
		{"format_id":"137","ext":"mp4","height":1080,"vcodec":"h264","acodec":"none","tbr":4000},
		{"format_id":"251-17","ext":"webm","vcodec":"none","acodec":"opus","abr":131.5,"language":"ta","language_preference":-1},
		{"format_id":"140-drc","ext":"m4a","vcodec":"none","acodec":"aac","abr":129.5,"language":"en","language_preference":10},
		{"format_id":"140-19","ext":"m4a","vcodec":"none","acodec":"aac","abr":129.4,"language":"en","language_preference":10}]}`), &info); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range info.list().Formats {
		ids = append(ids, f.ID)
	}
	if got := strings.Join(ids, " "); got != "137+140-19 134+140-19 140-19 140-drc" {
		t.Error(got)
	}
}
