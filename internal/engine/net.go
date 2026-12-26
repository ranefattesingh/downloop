package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lanehaul/internal/sys"
)

const DefaultUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Lanehaul/1.0"

type Login struct {
	Host     string `json:"host"`
	User     string `json:"user"`
	Password string `json:"password"`
}

// HTTPError is an answer other than 200 or 206.
type HTTPError struct {
	Status     int
	RetryAfter time.Duration
	Text       string
}

func (e *HTTPError) Error() string {
	switch e.Status {
	case 401:
		return "The site needs a user name and password. (401)"
	case 403:
		return "Access denied. The link may have expired; use Refresh link. (403)"
	case 404:
		return "The file was not found on the server. (404)"
	case 410:
		return "The link has expired; use Refresh link. (410)"
	}
	if e.Text == "" {
		e.Text = http.StatusText(e.Status)
	}
	return strings.TrimSpace(fmt.Sprintf("Server answered %d %s", e.Status, e.Text))
}

// Net opens links with one set of connection settings. It is immutable; settings changes make a new one.
type Net struct {
	proxyMode, proxyURL, userAgent string
	timeout                        time.Duration
	logins                         []Login
	transport                      *http.Transport
	dial                           func(ctx context.Context, network, addr string) (net.Conn, error)
	tls                            *tls.Config
}

// idleConn fails a read or write that makes no progress for the timeout.
type idleConn struct {
	net.Conn
	timeout time.Duration
}

func (c idleConn) Read(b []byte) (int, error) {
	_ = c.SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.Read(b)
}

func (c idleConn) Write(b []byte) (int, error) {
	_ = c.SetWriteDeadline(time.Now().Add(c.timeout))
	return c.Conn.Write(b)
}

func NewNet(mode, proxy, agent string, timeout time.Duration, logins []Login) *Net {
	if agent == "" {
		agent = DefaultUA
	}
	n := &Net{proxyMode: mode, proxyURL: proxy, userAgent: agent, timeout: timeout,
		logins: append([]Login(nil), logins...)}
	d := &net.Dialer{Timeout: timeout}
	n.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return idleConn{c, timeout}, nil
	}
	n.tls = &tls.Config{ClientSessionCache: tls.NewLRUClientSessionCache(32)}
	n.transport = &http.Transport{
		DialContext: n.dial, TLSClientConfig: n.tls, TLSHandshakeTimeout: timeout,
		DisableKeepAlives: true, DisableCompression: true, ReadBufferSize: 64 << 10,
		// Every segment needs its own connection, which HTTP/2 would merge into one.
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
		Proxy: func(r *http.Request) (*url.URL, error) {
			switch mode {
			case "manual":
				if proxy == "" {
					return nil, nil
				}
				if !strings.Contains(proxy, "://") {
					return url.Parse("http://" + proxy)
				}
				return url.Parse(proxy)
			case "system":
				return sys.Proxy(r)
			}
			return nil, nil
		},
	}
	return n
}

func (n *Net) loginFor(host string) *Login {
	host = strings.ToLower(host)
	for i := range n.logins {
		want := strings.ToLower(strings.TrimSpace(n.logins[i].Host))
		if want != "" && (host == want || strings.HasSuffix(host, "."+want)) {
			return &n.logins[i]
		}
	}
	return nil
}

// NormalizeURL trims, defaults the scheme to https and percent-encodes.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("That is not a valid link")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	switch u.Scheme {
	case "http", "https", "ftp", "ftps":
	default:
		return "", fmt.Errorf("Unsupported link type: %s", u.Scheme)
	}
	if u.Hostname() == "" {
		return "", errors.New("The link has no host name")
	}
	if u.Path == "" {
		u.Path = "/"
	}
	u.Fragment, u.RawFragment = "", ""
	var q strings.Builder
	for i := 0; i < len(u.RawQuery); i++ {
		if c := u.RawQuery[i]; c <= ' ' || c >= 0x7f || c == '"' || c == '<' || c == '>' {
			fmt.Fprintf(&q, "%%%02X", c)
		} else {
			q.WriteByte(c)
		}
	}
	u.RawQuery = q.String()
	return u.String(), nil
}

// Request describes one GET. Start < 0 asks for the whole file; End < 0 leaves the range open.
type Request struct {
	URL, Origin               string // credentials only ever go to Origin's host
	Referer, Cookies, Agent   string
	User, Password, Validator string
	Start, End                int64
}

type Response struct {
	Status int
	Header http.Header
	URL    string
	Body   io.ReadCloser
}

func basic(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

// Open follows redirects itself, so that cookies and logins never reach another host or plain HTTP.
func (n *Net) Open(ctx context.Context, r Request) (*Response, error) {
	if r.Origin == "" {
		r.Origin = r.URL
	}
	origin, err := url.Parse(r.Origin)
	if err != nil {
		return nil, err
	}
	at := r.URL
	for hop := 0; hop < 12; hop++ {
		u, err := url.Parse(at)
		if err != nil {
			return nil, err
		}
		trusted := u.Hostname() == origin.Hostname() && (u.Scheme != "http" || origin.Scheme == "http")
		var login *Login
		if u.User != nil {
			p, _ := u.User.Password()
			login = &Login{User: u.User.Username(), Password: p}
		} else if r.User != "" && trusted {
			login = &Login{User: r.User, Password: r.Password}
		} else {
			login = n.loginFor(u.Hostname())
		}
		if u.Scheme == "ftp" || u.Scheme == "ftps" {
			return n.openFTP(ctx, u, login, max(0, r.Start))
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
		if err != nil {
			return nil, err
		}
		h := req.Header
		h.Set("User-Agent", n.userAgent)
		if r.Agent != "" {
			h.Set("User-Agent", r.Agent)
		}
		h.Set("Accept", "*/*")
		h.Set("Accept-Encoding", "identity")
		if r.Referer != "" {
			h.Set("Referer", r.Referer)
		}
		if r.Cookies != "" && trusted {
			h.Set("Cookie", r.Cookies)
		}
		if login != nil {
			h.Set("Authorization", basic(login.User, login.Password))
		}
		if r.Start >= 0 {
			end := ""
			if r.End >= 0 {
				end = strconv.FormatInt(r.End-1, 10)
			}
			h.Set("Range", fmt.Sprintf("bytes=%d-%s", r.Start, end))
			if r.Validator != "" {
				h.Set("If-Range", r.Validator)
			}
		}
		resp, err := n.transport.RoundTrip(req)
		if err != nil {
			return nil, friendly(err, u.Hostname())
		}
		if loc := resp.Header.Get("Location"); loc != "" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
			resp.Body.Close()
			next, err := u.Parse(loc)
			if err != nil {
				return nil, errors.New("The site redirected to an invalid link")
			}
			if at, err = NormalizeURL(next.String()); err != nil {
				return nil, err
			}
			continue
		}
		if resp.StatusCode != 200 && resp.StatusCode != 206 {
			resp.Body.Close()
			wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			return nil, &HTTPError{Status: resp.StatusCode, RetryAfter: time.Duration(wait) * time.Second}
		}
		return &Response{resp.StatusCode, resp.Header, at, resp.Body}, nil
	}
	return nil, errors.New("Too many redirects")
}

func friendly(err error, host string) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var ne net.Error
	switch {
	case errors.As(err, &dns):
		return fmt.Errorf("Could not find the server %s", host)
	case errors.As(err, &cert), errors.As(err, &unknown):
		return fmt.Errorf("The site's security certificate is not valid: %w", err)
	case errors.As(err, &ne) && ne.Timeout():
		return errors.New("The connection timed out")
	}
	return fmt.Errorf("Connection failed: %w", err)
}

var contentRange = regexp.MustCompile(`(?i)^\s*bytes\s+(\d+)-(\d+)/(\d+|\*)`)

// parseRange reads "bytes 5-9/20" as 5, 10, 20. Total is -1 when unknown.
func parseRange(v string) (start, end, total int64, ok bool) {
	m := contentRange.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, 0, false
	}
	start, _ = strconv.ParseInt(m[1], 10, 64)
	end, _ = strconv.ParseInt(m[2], 10, 64)
	total = -1
	if m[3] != "*" {
		total, _ = strconv.ParseInt(m[3], 10, 64)
	}
	return start, end + 1, total, true
}
