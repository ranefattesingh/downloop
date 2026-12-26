package engine

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// What a link to a video site leads to. Any other link is "" and treated as a file.
const (
	OneVideo     = "video"
	ManyVideos   = "playlist"
	VideoInAList = "both"
)

var videoPages = []struct {
	host, path *regexp.Regexp
	kind       string
}{
	{regexp.MustCompile(`^vimeo\.com$`), regexp.MustCompile(`^/(channels/[^/]+/)?\d+`), OneVideo},
	{regexp.MustCompile(`^vimeo\.com$`), regexp.MustCompile(`^/(showcase|album)/\d+`), ManyVideos},
	{regexp.MustCompile(`^dailymotion\.com$`), regexp.MustCompile(`^/video/.`), OneVideo},
	{regexp.MustCompile(`^dailymotion\.com$`), regexp.MustCompile(`^/playlist/.`), ManyVideos},
	{regexp.MustCompile(`^dai\.ly$`), regexp.MustCompile(`^/.`), OneVideo},
	{regexp.MustCompile(`^twitch\.tv$`), regexp.MustCompile(`^/(videos/\d|[^/]+/clip/.)`), OneVideo},
	{regexp.MustCompile(`^clips\.twitch\.tv$`), regexp.MustCompile(`^/.`), OneVideo},
	{regexp.MustCompile(`^tiktok\.com$`), regexp.MustCompile(`^/@[^/]+/video/\d`), OneVideo},
	{regexp.MustCompile(`^youtube(-nocookie)?\.com$`), regexp.MustCompile(`^/(shorts|live|clip|embed|v)/.`), OneVideo},
	{regexp.MustCompile(`^youtube\.com$`), regexp.MustCompile(`^/(@|channel/|c/|user/).`), ManyVideos},
}

// MediaLink recognises pages of well-known video sites, without asking the network.
func MediaLink(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	for _, sub := range []string{"www.", "m.", "music."} {
		host = strings.TrimPrefix(host, sub)
	}
	q := u.Query()
	video, list := "", q.Get("list")
	switch {
	case host == "youtube.com" && u.Path == "/watch":
		video = q.Get("v")
	case host == "youtu.be":
		video = strings.Trim(u.Path, "/")
	case host == "youtube.com" && u.Path == "/playlist" && list != "":
		return ManyVideos
	default:
		for _, p := range videoPages {
			if p.host.MatchString(host) && p.path.MatchString(u.Path) {
				return p.kind
			}
		}
		return ""
	}
	switch {
	case video == "" && list == "":
		return ""
	case video == "":
		return ManyVideos
	case list == "" || strings.HasPrefix(list, "RD"): // RD lists are endless mixes made up by the site
		return OneVideo
	}
	return VideoInAList
}

type PlaylistItem struct {
	Number   int     `json:"number"` // place in the list, from 1
	Title    string  `json:"title"`
	URL      string  `json:"url"`
	Duration float64 `json:"duration"`
	Known    bool    `json:"known"` // already in the download list
}

type Playlist struct {
	Title   string         `json:"title"`
	Items   []PlaylistItem `json:"items"`
	Missing int            `json:"missing"` // private or deleted videos
}

// Playlist reads every entry of a playlist or channel, without opening each video.
func (n *Net) Playlist(ctx context.Context, link, referer string) (*Playlist, error) {
	info, err := n.ytInfo(ctx, 10*time.Minute, link, referer, "--yes-playlist", "--flat-playlist")
	if err != nil {
		return nil, err
	}
	out := &Playlist{Title: info.Title, Items: []PlaylistItem{}}
	seen := map[string]bool{}
	var walk func([]*ytInfo)
	walk = func(all []*ytInfo) {
		for _, e := range all {
			if e == nil {
				out.Missing++
				continue
			}
			if e.Entries != nil { // a channel holds one list for each of its tabs
				walk(e.Entries)
				continue
			}
			raw := e.URL
			if raw == "" {
				raw = e.Page
			}
			address, err := NormalizeURL(raw)
			if err != nil || e.Title == "[Private video]" || e.Title == "[Deleted video]" {
				out.Missing++
				continue
			}
			if seen[address] {
				continue
			}
			seen[address] = true
			it := PlaylistItem{Number: len(out.Items) + 1, Title: e.Title, URL: address, Duration: e.Duration}
			if it.Title == "" {
				it.Title = fmt.Sprintf("Video %d", it.Number)
			}
			out.Items = append(out.Items, it)
		}
	}
	walk(info.Entries)
	if len(out.Items) == 0 {
		return nil, fatal("No playlist was found there. Private playlists cannot be read.")
	}
	if out.Title == "" {
		out.Title = "Playlist"
	}
	return out, nil
}

// qualityFormat turns a choice such as "q:1080" into yt-dlp's language. Anything else is a format of its own.
func qualityFormat(f string, join bool) string {
	q, ok := strings.CutPrefix(f, "q:")
	if f != "" && !ok {
		return f
	}
	if q == "sound" {
		return "ba[ext=m4a]/ba/b"
	}
	limit := ""
	if h, err := strconv.Atoi(q); err == nil {
		limit = fmt.Sprintf("[height<=?%d]", h)
	}
	if !join { // without ffmpeg only files that hold both picture and sound are of use
		return "b" + limit + "/b"
	}
	return "bv*" + limit + "+ba/b" + limit + "/bv*+ba/b"
}

func titleName(title string) string {
	return SafeName(strings.NewReplacer("/", "-", "\\", "-").Replace(title))
}

// PlaylistFolder is where a playlist goes unless the user picks another place.
func (m *Manager) PlaylistFolder(title, quality string) string {
	return filepath.Join(m.FolderFor(mediaCategory(quality)), titleName(title))
}

func mediaCategory(format string) string {
	if format == "q:sound" {
		return "Music"
	}
	return "Video"
}

// AddPlaylist puts the chosen entries in a queue, in their order, and returns how many there were.
// width is the number of digits in front of each name; 0 leaves the numbers out.
func (m *Manager) AddPlaylist(items []PlaylistItem, d Download, width int) (int, error) {
	n, used, ext := 0, map[string]bool{}, ".mp4"
	if d.MediaFormat == "q:sound" {
		ext = ".m4a"
	}
	d.Kind, d.Category = "media", mediaCategory(d.MediaFormat)
	for _, it := range items {
		name := it.Title
		if width > 0 {
			name = fmt.Sprintf("%0*d %s", width, it.Number, name)
		}
		// two entries with one title must not end up in one file
		plain := name
		for i := 2; used[strings.ToLower(titleName(name+ext))]; i++ {
			name = fmt.Sprintf("(%d) %s", i, plain)
		}
		used[strings.ToLower(titleName(name+ext))] = true
		d.URL, d.Filename = it.URL, name+ext
		if _, err := m.Add(d, false); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
