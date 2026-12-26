package sys

import "testing"

func TestWindowsProxy(t *testing.T) {
	for _, c := range [][5]string{
		{"p:80", "", "https", "x.org", "http://p:80"},
		{"http=a:1;https=b:2", "", "https", "x.org", "http://b:2"},
		{"socks=c:3", "", "http", "x.org", "socks5://c:3"},
		{"p:80", "*.corp.example;<local>", "http", "a.corp.example", ""},
		{"p:80", "<local>", "http", "printer", ""},
	} {
		u, err := parseWindowsProxy(c[0], c[1], c[2], c[3])
		got := ""
		if u != nil {
			got = u.String()
		}
		if err != nil || got != c[4] {
			t.Errorf("%v: got %q %v", c, got, err)
		}
	}
}
