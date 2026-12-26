// Package api is the loopback address the browser extension and `downloop <link>` talk to.
//
// Every request needs the pairing token. No CORS headers are sent, so web pages cannot call it, and
// the Host check stops DNS rebinding.
package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	header    = "X-Downloop-Token"
	oldHeader = "X-Lanehaul-Token" // used up to version 1.0, when the program was called Lanehaul
)

type Payload struct {
	URL      string   `json:"url"`
	URLs     []string `json:"urls"`
	Referer  string   `json:"referer"`
	Cookies  string   `json:"cookies"`
	Agent    string   `json:"user_agent"`
	Filename string   `json:"filename"`
	Playlist bool     `json:"playlist"` // for "media": the whole list, not one video
	Streams  []string `json:"streams"`  // for "media": what the page played, best first
}

func Token(home string) (string, error) {
	file := filepath.Join(home, "token")
	if raw, err := os.ReadFile(file); err == nil && len(raw) > 20 {
		return strings.TrimSpace(string(raw)), nil
	}
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	t := base64.RawURLEncoding.EncodeToString(b)
	return t, os.WriteFile(file, []byte(t), 0o600)
}

// Serve answers until ctx ends. handle runs for "add", "batch", "media" and "show".
func Serve(ctx context.Context, home string, port int, ping func() map[string]any, handle func(string, Payload) error) (int, error) {
	token, err := Token(home)
	if err != nil {
		return 0, err
	}
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ping", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, ping()) })
	mux.HandleFunc("POST /v1/{action}", func(w http.ResponseWriter, r *http.Request) {
		action := r.PathValue("action")
		switch action {
		case "add", "batch", "media", "show":
		default:
			reply(w, 404, map[string]string{"error": "Unknown address"})
			return
		}
		var p Payload
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&p)
		if err == nil {
			err = handle(action, p)
		}
		if err != nil {
			reply(w, 400, map[string]string{"error": err.Error()})
			return
		}
		reply(w, 200, map[string]bool{"ok": true})
	})
	guard := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		given := r.Header.Get(header)
		if given == "" {
			given = r.Header.Get(oldHeader) // an extension from version 1.0
		}
		if (host != "127.0.0.1" && host != "localhost") || subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			reply(w, 403, map[string]string{"error": "Not paired"})
			return
		}
		mux.ServeHTTP(w, r)
	})
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return 0, err
	}
	srv := &http.Server{Handler: guard, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	context.AfterFunc(ctx, func() { srv.Close() })
	go func() { _ = srv.Serve(ln) }()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// Call asks a running Downloop. It fails when there is none.
func Call(home string, port int, action string, p *Payload) error {
	token, err := os.ReadFile(filepath.Join(home, "token"))
	if err != nil {
		return err
	}
	method, body := "GET", io.Reader(nil)
	if p != nil {
		raw, _ := json.Marshal(p)
		method, body = "POST", bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d/v1/%s", port, action), body)
	if err != nil {
		return err
	}
	req.Header.Set(header, string(token))
	req.Header.Set(oldHeader, string(token))
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var out struct{ Error string }
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s", out.Error)
	}
	return nil
}
