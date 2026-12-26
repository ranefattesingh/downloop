package engine

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SubTrack is a subtitle language that a video offers. Auto ones were made by the site's speech recognition.
type SubTrack struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Auto bool   `json:"auto"`
}

type ytTrack struct {
	Name string `json:"name"`
}

const original = "-orig" // YouTube's mark for captions in the spoken language; all others are translated from it

func (info *ytInfo) tracks() []SubTrack {
	out := []SubTrack{}
	add := func(all map[string][]ytTrack, auto bool) {
		for code, t := range all {
			if len(t) == 0 || code == "live_chat" || (auto && !strings.HasSuffix(code, original) && code != info.Language) {
				continue
			}
			name := t[0].Name
			if name == "" {
				name = strings.TrimSuffix(code, original)
			}
			out = append(out, SubTrack{code, name, auto})
		}
	}
	add(info.Subtitles, false)
	add(info.Captions, true)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Auto != out[j].Auto {
			return out[j].Auto
		}
		return out[i].Code < out[j].Code
	})
	return out
}

func languages(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' })
}

// pickSubs finds the tracks for languages such as "en, fr". Subtitles made by people come first.
func (info *ytInfo) pickSubs(wanted string, auto bool) (codes, missing []string) {
	find := func(all map[string][]ytTrack, want string) string {
		codes := make([]string, 0, len(all))
		for c, t := range all {
			if len(t) > 0 && c != "live_chat" {
				codes = append(codes, c)
			}
		}
		sort.Strings(codes)
		for _, try := range []func(string) bool{
			func(c string) bool { return strings.EqualFold(c, want+original) },
			func(c string) bool { return strings.EqualFold(c, want) },
			func(c string) bool { return strings.HasPrefix(strings.ToLower(c), strings.ToLower(want)+"-") },
		} {
			for _, c := range codes {
				if try(c) {
					return c
				}
			}
		}
		return ""
	}
	for _, want := range languages(wanted) {
		code := find(info.Subtitles, want)
		if code == "" && auto {
			code = find(info.Captions, want)
		}
		if code == "" {
			missing = append(missing, want)
		} else {
			codes = append(codes, code)
		}
	}
	return codes, missing
}

func subArgs(codes []string, auto, embed, ffmpeg bool) []string {
	if len(codes) == 0 {
		return nil
	}
	args := []string{"--sub-langs", strings.Join(codes, ","), "--sub-format", "srt/vtt/best"}
	if auto {
		args = append(args, "--write-auto-subs")
	}
	if ffmpeg {
		args = append(args, "--convert-subs", "srt")
	}
	if embed && ffmpeg { // MKV takes every kind of picture, sound and subtitle
		return append(args, "--embed-subs", "--merge-output-format", "mkv")
	}
	return append(args, "--write-subs")
}

func subFiles(video string, codes []string) (out []string) {
	stem := strings.TrimSuffix(video, filepath.Ext(video))
	for _, c := range codes {
		for _, ext := range []string{".srt", ".vtt", ".ass", ".ttml"} {
			if p := stem + "." + c + ext; exists(p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
