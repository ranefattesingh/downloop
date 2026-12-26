package api

import (
	"fmt"
	"net/http"
	"testing"
)

func TestTokenAndHost(t *testing.T) {
	home, got := t.TempDir(), ""
	port, err := Serve(t.Context(), home, 0, func() map[string]any { return map[string]any{"app": "Lanehaul"} },
		func(a string, p Payload) error {
			if p.URL == "bad" {
				return fmt.Errorf("no")
			}
			got = a + " " + p.URL
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if err := Call(home, port, "ping", nil); err != nil {
		t.Fatal(err)
	}
	if err := Call(home, port, "add", &Payload{URL: "http://x/y"}); err != nil || got != "add http://x/y" {
		t.Fatal(err, got)
	}
	if Call(home, port, "add", &Payload{URL: "bad"}) == nil || Call(home, port, "other", &Payload{}) == nil {
		t.Fatal("errors must be reported")
	}
	token, _ := Token(home)
	for _, c := range [][2]string{{"", ""}, {"wrong", ""}, {token, "evil.example"}} {
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/v1/ping", port), nil)
		req.Header.Set(header, c[0])
		if c[1] != "" {
			req.Host = c[1]
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%v: %d", c, resp.StatusCode)
		}
	}
}
