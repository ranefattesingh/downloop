// Command downloop is the Downloop download manager.
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"downloop/extension"
	"downloop/internal/api"
	"downloop/internal/engine"
)

const title = "Downloop"

var version = "dev" // set by the release build

//go:embed frontend
var frontend embed.FS

//go:embed icon.png
var icon []byte

func main() {
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "%s %s\n\ndownloop [link ...]                 open the app, or add links to the running one\ndownloop -get [options] link ...    download here in the terminal\n\n", title, version)
		flag.PrintDefaults()
	}
	get := flag.Bool("get", false, "download in the terminal, without the window")
	folder := flag.String("d", ".", "folder for -get")
	conns := flag.Int("x", 8, "connections for -get (1-32)")
	hidden := flag.Bool("hidden", false, "start in the tray")
	show := flag.Bool("version", false, "print the version")
	flag.Parse()
	if *show {
		fmt.Println("Downloop", version)
		return
	}
	if *get {
		os.Exit(terminal(flag.Args(), *folder, *conns))
	}
	if err := window(flag.Args(), *hidden); err != nil {
		fmt.Fprintln(os.Stderr, "downloop:", err)
		os.Exit(1)
	}
}

func window(links []string, hidden bool) error {
	home := engine.HomeDir()
	old := engine.OldHome(home)
	if old != "" {
		if api.Call(old, engine.SavedPort(old), "ping", nil) == nil {
			text := "Lanehaul, the older version of Downloop, is still running. Quit it from its tray icon, then start Downloop again."
			tell(text)
			return errors.New(text)
		}
		if err := engine.Adopt(old, home); err != nil {
			text := fmt.Sprintf("Your downloads and settings from Lanehaul could not be taken over: %v", err)
			tell(text)
			return errors.New(text)
		}
	}
	links = localTorrents(home, links)
	if port := engine.SavedPort(home); api.Call(home, port, "ping", nil) == nil {
		if len(links) == 0 {
			return api.Call(home, port, "show", &api.Payload{})
		}
		for _, l := range links {
			if err := api.Call(home, port, "add", &api.Payload{URL: l}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := checkSystem(); err != nil {
		return err
	}
	a := &App{home: home, extension: filepath.Join(home, "extension")}
	m, err := engine.OpenManager(home, a.event)
	if err != nil {
		return err
	}
	a.m = m
	defer m.Close()
	if err := extension.Unpack(a.extension); err != nil {
		a.problem = "The browser extension could not be written: " + err.Error()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := api.Serve(ctx, home, m.Settings().Port, a.ping, a.request); err != nil {
		a.problem = fmt.Sprintf("Port %d is in use, so the browser extension cannot connect. Change it in Settings, Browser.", m.Settings().Port)
	}
	for _, l := range links {
		if link, err := engine.CleanLink(l); err == nil {
			a.push(Request{Action: "add", Payload: api.Payload{URL: link}})
		}
	}
	assets, err := fs.Sub(frontend, "frontend")
	if err != nil {
		return err
	}
	a.notes = notifications.New()
	app := application.New(application.Options{
		Name: title, Description: "The all-in-one download manager", Icon: icon,
		Services: []application.Service{application.NewService(a)},
		Assets:   application.AssetOptions{Handler: application.AssetFileServerFS(assets)},
		Linux:    application.LinuxOptions{ProgramName: "downloop", ApplicationID: "io.github.downloop", DisableQuitOnLastWindowClosed: true},
		Windows:  application.WindowsOptions{DisableQuitOnLastWindowClosed: true},
	})
	a.app = app
	a.win = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: title, Width: 1120, Height: 700, MinWidth: 720, MinHeight: 460, URL: "/", Hidden: hidden,
		BackgroundColour: application.NewRGB(241, 244, 243),
	})
	a.win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if a.quitting.Load() {
			return
		}
		e.Cancel()
		if m.Settings().CloseToTray {
			a.win.Hide()
		} else {
			a.Quit()
		}
	})
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { a.front() })
	tray := app.SystemTray.New()
	tray.SetIcon(icon)
	tray.SetTooltip(title)
	menu := app.Menu.New()
	menu.Add("Show Downloop").OnClick(func(*application.Context) { a.front() })
	menu.Add("Pause all").OnClick(func(*application.Context) {
		for _, r := range m.Rows() {
			if r.Status == engine.Active {
				m.Pause(r.ID)
			}
		}
	})
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { a.Quit() })
	tray.SetMenu(menu)
	tray.OnClick(a.front)
	if old != "" && m.Settings().Autostart {
		if err := a.autostart(true); err != nil {
			a.problem = "Starting with the computer could not be set up again: " + err.Error()
		}
	}
	go a.background(ctx)
	return app.Run()
}

// localTorrents replaces .torrent files on this computer, which file managers hand over, by their magnet links.
func localTorrents(home string, links []string) []string {
	out := slices.Clone(links)
	for i, l := range out {
		path := l
		if u, err := url.Parse(l); err == nil && u.Scheme == "file" {
			path = u.Path
			if filepath.VolumeName(strings.TrimPrefix(path, "/")) != "" {
				path = strings.TrimPrefix(path, "/") // file:///C:/x
			}
		}
		if !strings.EqualFold(filepath.Ext(path), ".torrent") {
			continue
		}
		if raw, err := os.ReadFile(path); err == nil {
			if magnet, err := engine.SaveTorrent(home, raw); err == nil {
				out[i] = magnet
			}
		}
	}
	return out
}

func terminal(links []string, folder string, conns int) int {
	home, err := os.MkdirTemp("", "downloop-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(home)
	folder, _ = filepath.Abs(folder)
	m, err := engine.OpenManager(home, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer m.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	st, _ := os.Stderr.Stat()
	live, code := st.Mode()&os.ModeCharDevice != 0, 0
	var all []string
	for _, l := range localTorrents(home, links) {
		if engine.TorrentLink(l) && !strings.HasPrefix(strings.ToLower(l), "magnet:") {
			t, err := m.ReadTorrent(ctx, engine.Request{URL: l})
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", l, err)
				code = 1
				continue
			}
			l = t.URL
		}
		if engine.MediaLink(l) != engine.ManyVideos {
			all = append(all, l)
			continue
		}
		p, err := m.Network().Playlist(ctx, l, "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", l, err)
			code = 1
			continue
		}
		for _, it := range p.Items {
			all = append(all, it.URL)
		}
	}
	for _, l := range all {
		id, err := m.Add(engine.Download{URL: l, Folder: folder, Connections: conns}, true)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
			continue
		}
		for {
			r := m.Rows()
			d := r[len(r)-1]
			if ctx.Err() != nil {
				m.Remove(id, false)
				fmt.Fprintln(os.Stderr, "\nStopped")
				return 1
			}
			if d.Status == engine.Done {
				if live {
					fmt.Fprint(os.Stderr, "\r\033[K")
				}
				fmt.Println(d.Path)
				break
			}
			if d.Status == engine.Failed {
				fmt.Fprintf(os.Stderr, "%s: %s\n", l, d.Error)
				m.Remove(id, false)
				code = 1
				break
			}
			if live {
				pct := fmt.Sprintf("%d B", d.Received)
				if d.Total > 0 {
					pct = fmt.Sprintf("%5.1f%%", float64(d.Received)*100/float64(d.Total))
				}
				fmt.Fprintf(os.Stderr, "\r%s  %.1f MB/s  %.50s\033[K", pct, d.Speed/1e6, d.Filename)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return code
}
