package engine

import (
	"context"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

type GrabOptions struct {
	Start    string   `json:"start"`
	Depth    int      `json:"depth"`
	Exts     []string `json:"exts"`
	SameHost bool     `json:"sameHost"`
}

const maxPages = 200

func urlExt(u *url.URL) string { return strings.ToLower(strings.TrimPrefix(path.Ext(u.Path), ".")) }

func isPage(ext string) bool {
	switch ext {
	case "", "html", "htm", "php", "asp", "aspx", "jsp", "xhtml", "shtml", "cgi":
		return true
	}
	return false
}

type robots []struct {
	allow bool
	size  int
	match *regexp.Regexp
}

// parseRobots keeps the rules of the group that names us, else those for everyone.
func parseRobots(text string) robots {
	groups := map[string]robots{}
	var agents []string
	inRules := false
	for _, line := range strings.Split(text, "\n") {
		line, _, _ = strings.Cut(line, "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		switch key {
		case "user-agent":
			if inRules {
				agents, inRules = nil, false
			}
			agents = append(agents, strings.ToLower(value))
			groups[strings.ToLower(value)] = append(robots{}, groups[strings.ToLower(value)]...)
		case "allow", "disallow":
			inRules = true
			if value == "" {
				continue
			}
			expr := strings.ReplaceAll(regexp.QuoteMeta(value), `\*`, ".*")
			if strings.HasSuffix(expr, `\$`) {
				expr = strings.TrimSuffix(expr, `\$`) + "$"
			}
			re, err := regexp.Compile("^" + expr)
			if err != nil {
				continue
			}
			for _, a := range agents {
				groups[a] = append(groups[a], struct {
					allow bool
					size  int
					match *regexp.Regexp
				}{key == "allow", len(value), re})
			}
		}
	}
	if r, ok := groups["downloop"]; ok {
		return r
	}
	return groups["*"]
}

func (r robots) allowed(p string) bool {
	ok, size := true, -1
	for _, rule := range r {
		if rule.match.MatchString(p) && (rule.size > size || rule.size == size && rule.allow) {
			ok, size = rule.allow, rule.size
		}
	}
	return ok
}

func pageLinks(body io.Reader) (base string, links, assets []string) {
	z := html.NewTokenizer(body)
	for {
		switch z.Next() {
		case html.ErrorToken:
			return
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			at := map[string]string{}
			for _, a := range t.Attr {
				at[a.Key] = a.Val
			}
			switch t.Data {
			case "base":
				base = at["href"]
			case "a", "area":
				if at["href"] != "" {
					links = append(links, at["href"])
				}
			case "img", "source", "video", "audio", "embed", "track":
				if at["src"] != "" {
					assets = append(assets, at["src"])
				}
				for _, p := range strings.Split(at["srcset"], ",") {
					if f := strings.Fields(p); len(f) > 0 {
						assets = append(assets, f[0])
					}
				}
			}
		}
	}
}

// Grab walks pages from a start address and reports the files they link to.
func (n *Net) Grab(ctx context.Context, o GrabOptions, onFile func(string), onPage func(link string, read, left int)) (int, error) {
	start, err := NormalizeURL(o.Start)
	if err != nil {
		return 0, err
	}
	first, _ := url.Parse(start)
	want := map[string]bool{}
	for _, e := range o.Exts {
		want[strings.ToLower(strings.TrimPrefix(e, "."))] = true
	}
	type page struct {
		link  string
		level int
	}
	todo, seen, files, rules := []page{{start, 0}}, map[string]bool{start: true}, map[string]bool{}, map[string]robots{}
	add := func(link string) {
		if !files[link] {
			files[link] = true
			onFile(link)
		}
	}
	get := func(link string) (*Response, error) {
		return n.Open(ctx, Request{URL: link, Referer: start, Start: -1, End: -1})
	}
	allowed := func(u *url.URL) bool {
		root := u.Scheme + "://" + u.Host
		r, ok := rules[root]
		if !ok {
			if resp, err := get(root + "/robots.txt"); err == nil {
				text, _ := io.ReadAll(io.LimitReader(resp.Body, 500_000))
				resp.Body.Close()
				r = parseRobots(string(text))
			}
			rules[root] = r
		}
		return r.allowed(u.RequestURI())
	}
	read := 0
	for len(todo) > 0 && read < maxPages && ctx.Err() == nil {
		p := todo[0]
		todo = todo[1:]
		u, _ := url.Parse(p.link)
		if !allowed(u) {
			continue
		}
		onPage(p.link, read, len(todo))
		resp, err := get(p.link)
		if err != nil {
			if read == 0 && p.level == 0 {
				return 0, err
			}
			continue
		}
		read++
		if !strings.Contains(resp.Header.Get("Content-Type"), "html") {
			resp.Body.Close()
			if len(want) == 0 || want[strings.ToLower(strings.TrimPrefix(path.Ext(GuessName(resp.URL, resp.Header)), "."))] {
				add(p.link)
			}
			continue
		}
		base, links, assets := pageLinks(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		from, _ := url.Parse(resp.URL)
		if b, err := from.Parse(base); err == nil {
			from = b
		}
		for i, raw := range append(links, assets...) {
			asset := i >= len(links)
			v, err := from.Parse(strings.TrimSpace(raw))
			if err != nil {
				continue
			}
			link, err := NormalizeURL(v.String())
			if err != nil {
				continue
			}
			ext := urlExt(v)
			if want[ext] || len(want) == 0 && (asset || !isPage(ext)) {
				add(link)
			} else if !asset && isPage(ext) && p.level < o.Depth && !seen[link] && (!o.SameHost || v.Hostname() == first.Hostname()) {
				seen[link] = true
				todo = append(todo, page{link, p.level + 1})
			}
		}
	}
	return len(files), nil
}
