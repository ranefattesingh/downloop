package engine

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Category struct {
	Name   string `json:"name"`
	Folder string `json:"folder"`
	Exts   string `json:"exts"`
}

func defaultCategories() []Category {
	return []Category{
		{"Archives", "Archives", "zip rar 7z tar gz tgz bz2 xz zst iso img lz4 cab"},
		{"Documents", "Documents", "pdf doc docx odt rtf txt epub mobi xls xlsx ods ppt pptx odp csv md"},
		{"Music", "Music", "mp3 flac ogg opus wav m4a aac wma aiff"},
		{"Programs", "Programs", "exe msi deb rpm appimage dmg pkg apk jar run flatpakref bin sh"},
		{"Video", "Video", "mp4 mkv webm avi mov wmv flv mpg mpeg m4v ts 3gp ogv"},
		{"Pictures", "Pictures", "jpg jpeg png gif webp svg bmp tif tiff avif heic psd"},
	}
}

var (
	badChars  = regexp.MustCompile(`[\x00-\x1f\x7f<>:"|?*]`)
	reserved  = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com\d|lpt\d)(\.|$)`)
	plainName = regexp.MustCompile(`(?i)filename\s*=\s*(?:"([^"]*)"|([^;]+))`)
	hasExt    = regexp.MustCompile(`\.[A-Za-z0-9]{2,5}$`)
	typeExt   = map[string]string{"text/html": ".html", "text/plain": ".txt", "application/pdf": ".pdf",
		"application/zip": ".zip", "application/json": ".json", "application/gzip": ".gz",
		"application/x-7z-compressed": ".7z", "application/vnd.rar": ".rar", "application/x-tar": ".tar",
		"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp",
		"image/svg+xml": ".svg", "audio/mpeg": ".mp3", "audio/mp4": ".m4a", "audio/ogg": ".ogg",
		"audio/flac": ".flac", "video/mp4": ".mp4", "video/webm": ".webm", "video/x-matroska": ".mkv",
		"text/csv": ".csv", "application/epub+zip": ".epub"}
)

// SafeName makes a name valid on Windows, macOS and Linux and strips any folder part.
func SafeName(name string) string {
	name = strings.ToValidUTF8(strings.ReplaceAll(name, "\\", "/"), "_")
	name = badChars.ReplaceAllString(name[strings.LastIndex(name, "/")+1:], "_")
	name = strings.Trim(name, " .")
	if name == "" {
		return "download"
	}
	if reserved.MatchString(name) {
		name = "_" + name
	}
	if ext := filepath.Ext(name); len(name) > 200 {
		if len(ext) > 40 {
			ext = ""
		}
		stem := name[:200-len(ext)]
		for !utf8.ValidString(stem) {
			stem = stem[:len(stem)-1]
		}
		name = stem + ext
	}
	return name
}

func fromDisposition(v string) string {
	if v == "" {
		return ""
	}
	if _, p, err := mime.ParseMediaType(v); err == nil && p["filename"] != "" {
		return unescape(p["filename"])
	}
	if m := plainName.FindStringSubmatch(v); m != nil {
		return unescape(m[1] + strings.TrimSpace(m[2]))
	}
	return ""
}

func unescape(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

func GuessName(raw string, h http.Header) string {
	if name := fromDisposition(h.Get("Content-Disposition")); name != "" {
		return SafeName(name)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "download"
	}
	name, bare := path.Base(u.Path), strings.Trim(u.Path, "/") == ""
	if bare {
		name = u.Hostname()
	}
	kind, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	if bare || !hasExt.MatchString(name) {
		name += typeExt[kind]
	}
	return SafeName(name)
}

func Categorize(name string, cats []Category) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	for _, c := range cats {
		for _, e := range strings.Fields(strings.ReplaceAll(strings.ToLower(c.Exts), ",", " ")) {
			if ext != "" && e == ext {
				return c.Name
			}
		}
	}
	return "Other"
}

func uniquePath(p string) string {
	if _, err := os.Lstat(p); err != nil {
		return p
	}
	ext := filepath.Ext(p)
	stem := strings.TrimSuffix(p, ext)
	if strings.HasSuffix(stem, ".tar") {
		stem, ext = strings.TrimSuffix(stem, ".tar"), ".tar"+ext
	}
	for n := 1; ; n++ {
		q := fmt.Sprintf("%s (%d)%s", stem, n, ext)
		if _, err := os.Lstat(q); err != nil {
			return q
		}
	}
}

var pattern = regexp.MustCompile(`\[(\d+)-(\d+)\]|\[([a-z])-([a-z])\]|\[([A-Z])-([A-Z])\]`)

const maxPattern = 5000

// ExpandPattern turns a[01-03].jpg into a01, a02, a03. [a-e] works too, and several groups multiply.
func ExpandPattern(s string) ([]string, error) {
	tooMany := fmt.Errorf("That pattern makes more than %d links", maxPattern)
	m := pattern.FindStringSubmatchIndex(s)
	if m == nil {
		return []string{s}, nil
	}
	group := func(i int) string {
		if m[2*i] < 0 {
			return ""
		}
		return s[m[2*i]:m[2*i+1]]
	}
	var items []string
	if a := group(1); a != "" {
		lo, e1 := strconv.Atoi(a)
		hi, e2 := strconv.Atoi(group(2))
		if e1 != nil || e2 != nil || hi-lo >= maxPattern {
			return nil, tooMany
		}
		width := 0
		if a[0] == '0' {
			width = len(a)
		}
		for i := lo; i <= hi; i++ {
			items = append(items, fmt.Sprintf("%0*d", width, i))
		}
	} else {
		a, b := group(3)+group(5), group(4)+group(6)
		for c := a[0]; c <= b[0]; c++ {
			items = append(items, string(c))
		}
	}
	if items == nil {
		return nil, errors.New("The range in the pattern runs backwards")
	}
	var out []string
	for _, it := range items {
		more, err := ExpandPattern(s[:m[0]] + it + s[m[1]:])
		if err != nil {
			return nil, err
		}
		if out = append(out, more...); len(out) > maxPattern {
			return nil, tooMany
		}
	}
	return out, nil
}

var linkText = regexp.MustCompile(`(?:(?:https?|ftps?)://|magnet:\?)[^\s"'<>]+`)

func FindLinks(text string) []string {
	out, seen := []string{}, map[string]bool{}
	for _, u := range linkText.FindAllString(text, -1) {
		if u = strings.TrimRight(u, ".,;)>]"); !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}
