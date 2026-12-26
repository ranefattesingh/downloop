package engine

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var data = func() []byte {
	b := make([]byte, 6_000_000)
	rand.New(rand.NewSource(7)).Read(b)
	return b
}()

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

type hit struct {
	path string
	h    http.Header
}

// site is a badly behaved web server.
type site struct {
	*httptest.Server
	mu         sync.Mutex
	log        []hit
	live, peak int
	etag       string
	drops      int
	rate       int // bytes/s per connection
	body       []byte
	routes     map[string][2]string // path -> body, type
}

func newSite(t *testing.T) *site {
	s := &site{etag: `"v1"`, body: data, routes: map[string][2]string{}}
	s.Server = httptest.NewServer(s)
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	return s
}

func (s *site) set(f func()) { s.mu.Lock(); defer s.mu.Unlock(); f() }

func (s *site) hits() (out []hit) { s.set(func() { out = append(out, s.log...) }); return }

func (s *site) send(w http.ResponseWriter, b []byte) {
	for len(b) > 0 {
		n := min(8192, len(b))
		if _, err := w.Write(b[:n]); err != nil {
			return
		}
		b = b[n:]
		rate := 0
		s.set(func() { rate = s.rate })
		if rate > 0 {
			w.(http.Flusher).Flush()
			time.Sleep(time.Duration(n) * time.Second / time.Duration(rate))
		}
	}
}

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var live, drops int
	var etag string
	s.set(func() {
		s.live++
		s.peak = max(s.peak, s.live)
		s.log = append(s.log, hit{r.URL.RequestURI(), r.Header.Clone()})
		live, etag = s.live, s.etag
	})
	defer s.set(func() { s.live-- })
	p := r.URL.Path
	if v, ok := s.routes[p]; ok {
		w.Header().Set("Content-Type", v[1])
		io.WriteString(w, v[0])
		return
	}
	switch {
	case p == "/away":
		w.Header().Set("Location", strings.Replace(s.URL, "127.0.0.1", "localhost", 1)+"/file.bin")
		w.WriteHeader(302)
		return
	case p == "/busy" && live > 2:
		w.WriteHeader(503)
		return
	case p == "/private" && r.Header.Get("Authorization") != basic("ann", "pw"):
		w.WriteHeader(401)
		return
	case p == "/missing":
		w.WriteHeader(404)
		return
	case p == "/chunked":
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''na%C3%AFve.dat")
		w.(http.Flusher).Flush()
		s.send(w, s.body)
		return
	case p == "/plain":
		w.Header().Set("Content-Length", strconv.Itoa(len(s.body)))
		s.send(w, s.body)
		return
	}
	start, end := 0, len(s.body)
	w.Header().Set("ETag", etag)
	code := 200
	if rng := r.Header.Get("Range"); rng != "" && (r.Header.Get("If-Range") == "" || r.Header.Get("If-Range") == etag) {
		a, b, _ := strings.Cut(strings.TrimPrefix(rng, "bytes="), "-")
		start, _ = strconv.Atoi(a)
		if b != "" {
			end, _ = strconv.Atoi(b)
			end++
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(s.body)))
		code = 206
	}
	w.Header().Set("Content-Length", strconv.Itoa(end-start))
	w.WriteHeader(code)
	s.set(func() {
		if drops = s.drops; s.drops > 0 {
			s.drops--
		}
	})
	if drops > 0 && end-start > 200_000 {
		s.send(w, s.body[start:start+200_000])
		panic(http.ErrAbortHandler)
	}
	s.send(w, s.body[start:end])
}

func listen(t *testing.T, handle func(net.Conn)) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); handle(c) }()
		}
	}()
	return ln.Addr().String()
}

func ftpServer(t *testing.T, seen *sync.Map) string {
	return listen(t, func(c net.Conn) {
		say := func(s string) { fmt.Fprintf(c, "%s\r\n", s) }
		var data1 net.Listener
		rest := 0
		say("220 hi")
		in := bufio.NewScanner(c)
		for in.Scan() {
			cmd, arg, _ := strings.Cut(in.Text(), " ")
			switch cmd {
			case "USER":
				say("331 password")
			case "PASS":
				say("230 ok")
			case "TYPE":
				say("200 ok")
			case "SIZE":
				say(fmt.Sprintf("213 %d", len(data)))
			case "MDTM":
				say("213 20260101000000")
			case "REST":
				rest, _ = strconv.Atoi(arg)
				seen.Store(rest, true)
				say("350 ok")
			case "PASV":
				data1, _ = net.Listen("tcp", "127.0.0.1:0")
				p := data1.Addr().(*net.TCPAddr).Port
				say(fmt.Sprintf("227 ok (10,0,0,9,%d,%d)", p>>8, p&255))
			case "RETR":
				say("150 go")
				if d, err := data1.Accept(); err == nil {
					io.Copy(d, bytes.NewReader(data[rest:]))
					d.Close()
				}
				data1.Close()
				say("226 done")
			default:
				say("502 no")
			}
		}
	})
}

func join(a, b net.Conn) {
	go func() { io.Copy(a, b); a.Close() }()
	io.Copy(b, a)
	b.Close()
}

func socksServer(t *testing.T, seen *sync.Map) string {
	return listen(t, func(c net.Conn) {
		b := make([]byte, 300)
		read := func(n int) []byte { io.ReadFull(c, b[:n]); return b[:n] }
		read(int(read(2)[1]))
		c.Write([]byte{5, 2})
		user := string(read(int(read(2)[1])))
		pass := string(read(int(read(1)[0])))
		c.Write([]byte{1, 0})
		host := string(read(int(read(5)[4])))
		port := read(2)
		addr := fmt.Sprintf("127.0.0.1:%d", int(port[0])<<8|int(port[1]))
		seen.Store(user+":"+pass+"@"+host, true)
		c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		if up, err := net.Dial("tcp", addr); err == nil {
			join(c, up)
		}
	})
}
