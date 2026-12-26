package engine

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
)

type Probe struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Resumable bool   `json:"resumable"`
	Page      bool   `json:"page"`
}

// Probe looks at a link without downloading it.
func (n *Net) Probe(ctx context.Context, r Request) (*Probe, error) {
	r.Start, r.End = 0, -1
	resp, err := n.Open(ctx, r)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	p := &Probe{Name: GuessName(resp.URL, resp.Header), Size: -1,
		Page: strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html")}
	if _, _, total, ok := parseRange(resp.Header.Get("Content-Range")); ok && total >= 0 {
		p.Size, p.Resumable = total, true
	} else if v, err := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64); err == nil {
		p.Size = v
	}
	return p, nil
}

// remoteFile reads parts of a file on a server, keeping the last block.
type remoteFile struct {
	ctx  context.Context
	n    *Net
	r    Request
	size int64
	at   int64
	buf  []byte
}

func (f *remoteFile) ReadAt(p []byte, off int64) (int, error) {
	done := 0
	for done < len(p) {
		pos := off + int64(done)
		if pos >= f.size {
			return done, io.EOF
		}
		if pos < f.at || pos >= f.at+int64(len(f.buf)) {
			r := f.r
			r.Start, r.End = pos, min(f.size, pos+int64(max(chunk, len(p)-done)))
			resp, err := f.n.Open(f.ctx, r)
			if err != nil {
				return done, err
			}
			if resp.Status != 206 {
				resp.Body.Close()
				return done, errRangeIgnored
			}
			buf := make([]byte, r.End-r.Start)
			_, err = io.ReadFull(resp.Body, buf)
			resp.Body.Close()
			if err != nil {
				return done, err
			}
			f.at, f.buf = pos, buf
		}
		done += copy(p[done:], f.buf[pos-f.at:])
	}
	return done, nil
}

type ZipEntry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// ListZip shows what is in a remote archive by reading only its directory.
func (m *Manager) ListZip(ctx context.Context, id int64) ([]ZipEntry, error) {
	d, ok := m.Get(id)
	if !ok {
		return nil, errors.New("That download is gone")
	}
	n := m.network()
	r := Request{URL: d.URL, Referer: d.Referer, Cookies: d.Cookies, Agent: d.Agent, User: d.User, Password: d.Password}
	p, err := n.Probe(ctx, r)
	if err != nil {
		return nil, err
	}
	if !p.Resumable {
		return nil, errors.New("The server does not allow reading parts of this file")
	}
	z, err := zip.NewReader(&remoteFile{ctx: ctx, n: n, r: r, size: p.Size}, p.Size)
	if err != nil {
		return nil, err
	}
	out := []ZipEntry{}
	for _, f := range z.File {
		if !f.FileInfo().IsDir() {
			out = append(out, ZipEntry{f.Name, int64(f.UncompressedSize64)})
		}
	}
	return out, nil
}
