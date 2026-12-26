package engine

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"downloop/internal/sys"
)

const noTool = "Video downloads need yt-dlp. Install it and try again."

type Format struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Size  int64  `json:"size"`
}

type MediaInfo struct {
	Title     string     `json:"title"`
	Formats   []Format   `json:"formats"`
	Subtitles []SubTrack `json:"subtitles"`
}

type ytFormat struct {
	ID     string  `json:"format_id"`
	Ext    string  `json:"ext"`
	Note   string  `json:"format_note"`
	VCodec string  `json:"vcodec"`
	ACodec string  `json:"acodec"`
	Height float64 `json:"height"`
	FPS    float64 `json:"fps"`
	TBR    float64 `json:"tbr"`
	ABR    float64 `json:"abr"`
	Size   float64 `json:"filesize"`
	Approx float64 `json:"filesize_approx"`
	Lang   float64 `json:"language_preference"` // highest for the original sound, lower for dubbed
}

type ytInfo struct {
	Title    string     `json:"title"`
	Duration float64    `json:"duration"`
	URL      string     `json:"url"`
	Page     string     `json:"webpage_url"`
	Formats  []ytFormat `json:"formats"`
	Entries  []*ytInfo  `json:"entries"`
	Language string     `json:"language"`

	Subtitles map[string][]ytTrack `json:"subtitles"`
	Captions  map[string][]ytTrack `json:"automatic_captions"`
}

func (n *Net) ytArgs() []string {
	args := []string{"--ignore-config", "--no-warnings"}
	switch {
	case n.proxyMode == "manual" && n.proxyURL != "":
		args = append(args, "--proxy", n.proxyURL)
	case n.proxyMode == "none":
		args = append(args, "--proxy", "")
	}
	return args
}

func ytError(out []byte) error {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if s, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), "ERROR: "); ok {
			return fatal("%s", s)
		}
	}
	if s := lines[len(lines)-1]; s != "" {
		return fatal("%s", s)
	}
	return fatal("No video was found")
}

// onlyOne keeps a page with several videos, or a link into a playlist, to a single file.
var onlyOne = []string{"--no-playlist", "--playlist-items", "1"}

// ytInfo runs yt-dlp to describe a page.
func (n *Net) ytInfo(ctx context.Context, wait time.Duration, link, referer string, more ...string) (*ytInfo, error) {
	tool := sys.FindTool("yt-dlp")
	if tool == "" {
		return nil, fatal(noTool)
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	args := append(append(n.ytArgs(), "-J"), more...)
	if referer != "" {
		args = append(args, "--referer", referer)
	}
	cmd := exec.CommandContext(ctx, tool, append(args, "--", link)...)
	cmd.Env = sys.ToolEnv()
	sys.Background(cmd)
	cmd.Cancel = func() error { return sys.KillTree(cmd) }
	var out, bad bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fatal("The page took too long to answer")
		}
		return nil, ytError(bad.Bytes())
	}
	var info *ytInfo
	if err := json.Unmarshal(out.Bytes(), &info); err != nil {
		return nil, err
	}
	if info == nil {
		return nil, ytError(bad.Bytes())
	}
	return info, nil
}

// Formats asks yt-dlp what a page offers, best quality first.
func (n *Net) Formats(ctx context.Context, link, referer string) (*MediaInfo, error) {
	info, err := n.ytInfo(ctx, 2*time.Minute, link, referer, onlyOne...)
	if err != nil {
		return nil, err
	}
	if len(info.Entries) > 0 && info.Entries[0] != nil {
		info = info.Entries[0]
	}
	return info.list(), nil
}

func (info *ytInfo) list() *MediaInfo {
	size := func(f ytFormat) int64 { return int64(max(f.Size, f.Approx, f.TBR*125*info.Duration)) }
	rate := func(f ytFormat) float64 { return max(f.ABR, f.TBR) }
	var audio, video []ytFormat
	for _, f := range info.Formats {
		switch {
		case f.Ext == "mhtml":
		case f.VCodec == "none" && f.ACodec != "none":
			audio = append(audio, f)
		case f.VCodec != "none":
			video = append(video, f)
		}
	}
	if len(audio) > 0 { // keep to the original language: a dubbed track may have the higher rate
		best := slices.MaxFunc(audio, func(a, b ytFormat) int { return cmp.Compare(a.Lang, b.Lang) }).Lang
		dubbed := func(f ytFormat) bool { return f.ACodec != "none" && f.Lang < best }
		audio = slices.DeleteFunc(audio, dubbed)
		video = slices.DeleteFunc(video, func(f ytFormat) bool { return f.Lang < 0 && dubbed(f) }) // 0: the site does not say
	}
	flat := func(f ytFormat) bool { return strings.HasSuffix(f.ID, "-drc") } // loudness evened out
	sort.SliceStable(audio, func(i, j int) bool {
		if flat(audio[i]) != flat(audio[j]) {
			return flat(audio[j])
		}
		return rate(audio[i]) > rate(audio[j])
	})
	sort.SliceStable(video, func(i, j int) bool {
		if video[i].Height != video[j].Height {
			return video[i].Height > video[j].Height
		}
		return video[i].TBR > video[j].TBR
	})
	out := &MediaInfo{Title: info.Title, Formats: []Format{}, Subtitles: info.tracks()}
	if out.Title == "" {
		out.Title = "video"
	}
	seen := map[string]bool{}
	for _, f := range video {
		key := fmt.Sprint(f.Height, f.Ext, f.FPS)
		if f.Height > 0 && seen[key] {
			continue
		}
		seen[key] = true
		label := f.Note
		if f.Height > 0 {
			label = fmt.Sprintf("%.0fp", f.Height)
		} else if label == "" {
			label = f.ID
		}
		if f.FPS > 30 {
			label += fmt.Sprintf(" %.0f fps", f.FPS)
		}
		row := Format{f.ID, label + " · " + f.Ext, size(f)}
		if f.ACodec == "none" && len(audio) > 0 {
			row.ID += "+" + audio[0].ID
			row.Size += size(audio[0])
		}
		out.Formats = append(out.Formats, row)
	}
	for i, f := range audio {
		if i == 4 {
			break
		}
		label := "Audio only"
		if r := rate(f); r > 0 {
			label += fmt.Sprintf(" %.0f kbps", r)
		}
		out.Formats = append(out.Formats, Format{f.ID, label + " · " + f.Ext, size(f)})
	}
	if len(out.Formats) == 0 {
		out.Formats = append(out.Formats, Format{ID: "best", Label: "Best available"})
	}
	return out
}

// mediaTask lets a yt-dlp process do the transfer.
type mediaTask struct {
	m       *Manager
	dl      *Download
	done    chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	stopped atomic.Bool
	mu      sync.Mutex
	cmd     *exec.Cmd
	speed   float64
	lane    [4]int64
}

func newMediaTask(m *Manager, d *Download) *mediaTask {
	ctx, cancel := context.WithCancel(context.Background())
	return &mediaTask{m: m, dl: d, done: make(chan struct{}), ctx: ctx, cancel: cancel}
}

func (t *mediaTask) wait()               { <-t.done }
func (t *mediaTask) setLimit(int64)      {} // yt-dlp takes its limit when it starts
func (t *mediaTask) download() *Download { return t.dl }

func (t *mediaTask) stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped.Store(true)
	t.cancel()
	if t.cmd != nil {
		_ = sys.KillTree(t.cmd)
	}
}

func (t *mediaTask) stats() (float64, int, [][4]int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lane[2] <= 0 {
		return t.speed, 0, [][4]int64{}
	}
	return t.speed, 1, [][4]int64{t.lane}
}

func (t *mediaTask) run() {
	began := time.Now()
	var before float64
	t.m.update(func() { before = t.dl.Elapsed; t.dl.Phase = "Reading page"; t.m.place(t.dl) })
	err := t.withSubtitles(began, before)
	t.cancel()
	t.m.ended(t, err, t.stopped.Load(), before+time.Since(began).Seconds())
	close(t.done)
}

// withSubtitles looks up the wanted languages first. A video is not lost because its subtitles fail.
func (t *mediaTask) withSubtitles(began time.Time, before float64) error {
	d, _ := t.m.Get(t.dl.ID)
	if d.Subtitles == "" {
		return t.transfer(began, before, nil)
	}
	var codes, missing []string
	note := ""
	info, err := t.m.network().ytInfo(t.ctx, 2*time.Minute, d.URL, d.Referer, onlyOne...)
	if err == nil {
		if len(info.Entries) > 0 && info.Entries[0] != nil {
			info = info.Entries[0]
		}
		if codes, missing = info.pickSubs(d.Subtitles, d.AutoSubs); len(missing) > 0 {
			note = "no subtitles in " + strings.Join(missing, ", ")
		}
	} else if t.stopped.Load() {
		return context.Canceled
	}
	if err = t.transfer(began, before, codes); err != nil && len(codes) > 0 && !t.stopped.Load() {
		codes, note = nil, "the subtitles could not be downloaded"
		err = t.transfer(began, before, nil)
	}
	if err == nil {
		t.m.update(func() { t.dl.Note, t.dl.Extras = note, subFiles(t.dl.Path, codes) })
	}
	return err
}

func (t *mediaTask) transfer(began time.Time, before float64, subs []string) error {
	tool := sys.FindTool("yt-dlp")
	if tool == "" {
		return fatal(noTool)
	}
	d, _ := t.m.Get(t.dl.ID)
	if err := os.MkdirAll(d.Folder, 0o755); err != nil {
		return fatal("Could not create the folder: %v", err)
	}
	name := "%(title).180B.%(ext)s"
	if d.Filename != "" {
		name = strings.ReplaceAll(strings.TrimSuffix(d.Filename, filepath.Ext(d.Filename)), "%", "%%") + ".%(ext)s"
	}
	ffmpeg := sys.FindTool("ffmpeg") != ""
	format := qualityFormat(d.MediaFormat, ffmpeg)
	args := append(append(t.m.network().ytArgs(), onlyOne...), "--newline", "--progress", "--no-simulate", "--continue", "--no-mtime",
		"--encoding", "utf-8", "--progress-template",
		`download:LOOP {"got":%(progress.downloaded_bytes|0)d,"total":%(progress.total_bytes|0)d,`+
			`"about":%(progress.total_bytes_estimate|0)d,"speed":%(progress.speed|0)d}`,
		"--print", "after_move:LOOPFILE %(filepath)s", "-N", strconv.Itoa(max(1, min(16, d.Connections))),
		"-f", format, "-P", d.Folder, "-o", name)
	args = append(args, subArgs(subs, d.AutoSubs, d.EmbedSubs && d.MediaFormat != "q:sound", ffmpeg)...)
	rate := t.m.limiter.rate.Load()
	if d.Limit > 0 && (rate == 0 || d.Limit < rate) {
		rate = d.Limit
	}
	if rate > 0 {
		args = append(args, "-r", strconv.FormatInt(rate, 10))
	}
	if d.Referer != "" {
		args = append(args, "--referer", d.Referer)
	}
	if d.Agent != "" {
		args = append(args, "--user-agent", d.Agent)
	}
	cmd := exec.Command(tool, append(args, "--", d.URL)...)
	cmd.Env = append(sys.ToolEnv(), "PYTHONIOENCODING=utf-8")
	sys.Background(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	t.mu.Lock()
	if t.stopped.Load() {
		t.mu.Unlock()
		return context.Canceled
	}
	if err = cmd.Start(); err == nil {
		t.cmd = cmd
	}
	t.mu.Unlock()
	if err != nil {
		return err
	}
	var base, last int64
	var tail bytes.Buffer
	path := ""
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if p, ok := strings.CutPrefix(line, "LOOPFILE "); ok {
			path = p
			continue
		}
		raw, ok := strings.CutPrefix(line, "LOOP ")
		if !ok {
			if tail.Len() < 1<<16 {
				tail.WriteString(line + "\n")
			}
			continue
		}
		var p struct{ Got, Total, About, Speed int64 }
		if json.Unmarshal([]byte(raw), &p) != nil {
			continue
		}
		if p.Got < last { // the next stream (sound after picture) began
			base += last
		}
		last = p.Got
		got, total := base+last, int64(-1)
		if s := max(p.Total, p.About); s > 0 {
			total = base + s
		}
		t.mu.Lock()
		t.speed, t.lane = float64(p.Speed), [4]int64{0, got, total, 1}
		t.mu.Unlock()
		t.m.update(func() {
			t.dl.Phase, t.dl.Received, t.dl.Total = "Downloading", got, total
			t.dl.Elapsed = before + time.Since(began).Seconds()
		})
	}
	err = cmd.Wait()
	if t.stopped.Load() {
		return context.Canceled
	}
	info, statErr := os.Stat(path)
	if err != nil || path == "" || statErr != nil {
		return ytError(tail.Bytes())
	}
	sys.MarkDownloaded(path, d.URL)
	t.m.update(func() {
		t.dl.Path, t.dl.Filename = path, filepath.Base(path)
		t.dl.Received, t.dl.Total = info.Size(), info.Size()
	})
	return nil
}
