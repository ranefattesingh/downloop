package engine

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
)

type ftpBody struct {
	net.Conn
	ctl  io.Closer
	stop func() bool
}

func (b ftpBody) Close() error {
	b.stop()
	err := b.Conn.Close()
	b.ctl.Close()
	return err
}

// openFTP starts a passive binary transfer at `start` and answers in HTTP terms, so the
// segmented download treats both protocols alike.
func (n *Net) openFTP(ctx context.Context, u *url.URL, login *Login, start int64) (_ *Response, err error) {
	path := u.Path
	if strings.ContainsAny(path, "\r\n") {
		return nil, errors.New("Invalid FTP path")
	}
	if login == nil {
		login = &Login{User: "anonymous", Password: "downloop@"}
	}
	if strings.ContainsAny(login.User+login.Password, "\r\n") {
		return nil, errors.New("Invalid FTP login")
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "21"
	}
	raw, err := n.dial(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, friendly(err, host)
	}
	stopCtl := context.AfterFunc(ctx, func() { raw.Close() })
	c := textproto.NewConn(raw)
	defer func() {
		if err != nil {
			stopCtl()
			c.Close()
			var pe *textproto.Error
			if ctx.Err() != nil {
				err = ctx.Err()
			} else if errors.As(err, &pe) {
				switch pe.Code {
				case 530:
					err = &HTTPError{Status: 401}
				case 550:
					err = &HTTPError{Status: 404}
				default:
					err = fmt.Errorf("FTP: %s", pe.Msg)
				}
			}
		}
	}()
	cmd := func(expect int, format string, args ...any) (string, error) {
		if _, err := c.Cmd(format, args...); err != nil {
			return "", err
		}
		_, msg, err := c.ReadResponse(expect)
		return msg, err
	}
	if _, _, err = c.ReadResponse(2); err != nil {
		return nil, err
	}
	secure := u.Scheme == "ftps"
	tlsConf := n.tls.Clone()
	tlsConf.ServerName = host
	if secure {
		if _, err = cmd(2, "AUTH TLS"); err != nil {
			return nil, err
		}
		tc := tls.Client(raw, tlsConf)
		if err = tc.HandshakeContext(ctx); err != nil {
			return nil, friendly(err, host)
		}
		c = textproto.NewConn(tc)
	}
	if _, err = c.Cmd("USER %s", login.User); err != nil {
		return nil, err
	}
	code, _, err := c.ReadResponse(0)
	if err != nil {
		return nil, err
	}
	if code == 331 {
		if _, err = cmd(2, "PASS %s", login.Password); err != nil {
			return nil, err
		}
	} else if code/100 != 2 {
		return nil, &HTTPError{Status: 401}
	}
	if secure {
		for _, s := range []string{"PBSZ 0", "PROT P"} {
			if _, err = cmd(2, "%s", s); err != nil {
				return nil, err
			}
		}
	}
	if _, err = cmd(2, "TYPE I"); err != nil {
		return nil, err
	}
	h, size := http.Header{}, int64(-1)
	if msg, e := cmd(213, "SIZE %s", path); e == nil {
		size, _ = strconv.ParseInt(strings.TrimSpace(msg), 10, 64)
	}
	if msg, e := cmd(213, "MDTM %s", path); e == nil {
		h.Set("Last-Modified", strings.TrimSpace(msg))
	}
	var addr string
	if msg, e := cmd(229, "EPSV"); e == nil {
		if i := strings.Index(msg, "(|||"); i >= 0 {
			if p, _, ok := strings.Cut(msg[i+4:], "|"); ok {
				addr = net.JoinHostPort(host, p)
			}
		}
	}
	if addr == "" {
		msg, e := cmd(227, "PASV")
		if e != nil {
			return nil, e
		}
		i, j := strings.Index(msg, "("), strings.LastIndex(msg, ")")
		if i < 0 || j < i {
			return nil, errors.New("FTP: the server sent an invalid passive address")
		}
		f := strings.Split(msg[i+1:j], ",")
		if len(f) != 6 {
			return nil, errors.New("FTP: the server sent an invalid passive address")
		}
		hi, _ := strconv.Atoi(f[4])
		lo, _ := strconv.Atoi(f[5])
		addr = net.JoinHostPort(host, strconv.Itoa(hi<<8|lo)) // the given address may be a private one
	}
	ranged := size >= 0
	if ranged {
		if _, e := cmd(350, "REST %d", start); e != nil {
			ranged = false
		}
	}
	data, err := n.dial(ctx, "tcp", addr)
	if err != nil {
		return nil, friendly(err, host)
	}
	if _, err = cmd(1, "RETR %s", path); err != nil {
		data.Close()
		return nil, err
	}
	if secure {
		data = tls.Client(data, tlsConf)
	}
	status := 200
	if ranged {
		status = 206
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, size-1, size))
	} else if size >= 0 {
		h.Set("Content-Length", strconv.FormatInt(size, 10))
	}
	stopData := context.AfterFunc(ctx, func() { data.Close() })
	return &Response{status, h, u.String(), ftpBody{data, c, func() bool { stopCtl(); return stopData() }}}, nil
}
