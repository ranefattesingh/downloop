// Command icons makes the Windows .ico and macOS .icns from the PNG icon.
// Usage: go run ./scripts/icons cmd/lanehaul/icon.png <folder>
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/image/draw"
)

func main() {
	f, err := os.Open(os.Args[1])
	check(err)
	src, err := png.Decode(f)
	check(err)
	at := func(n int) []byte {
		dst := image.NewRGBA(image.Rect(0, 0, n, n))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
		var b bytes.Buffer
		check(png.Encode(&b, dst))
		return b.Bytes()
	}

	sizes := []int{16, 24, 32, 48, 64, 128, 256}
	var ico, body bytes.Buffer
	check(binary.Write(&ico, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))}))
	for _, n := range sizes {
		p := at(n)
		ico.Write([]byte{byte(n), byte(n), 0, 0, 1, 0, 32, 0}) // 256 wraps to 0, as the format wants
		check(binary.Write(&ico, binary.LittleEndian, []uint32{uint32(len(p)), uint32(6 + 16*len(sizes) + body.Len())}))
		body.Write(p)
	}
	ico.Write(body.Bytes())
	check(os.WriteFile(filepath.Join(os.Args[2], "lanehaul.ico"), ico.Bytes(), 0o644))

	var icns bytes.Buffer
	for _, e := range []struct {
		kind string
		size int
	}{{"ic11", 32}, {"ic12", 64}, {"ic07", 128}, {"ic08", 256}} {
		p := at(e.size)
		icns.WriteString(e.kind)
		check(binary.Write(&icns, binary.BigEndian, uint32(len(p)+8)))
		icns.Write(p)
	}
	head := append([]byte("icns"), binary.BigEndian.AppendUint32(nil, uint32(icns.Len()+8))...)
	check(os.WriteFile(filepath.Join(os.Args[2], "lanehaul.icns"), append(head, icns.Bytes()...), 0o644))
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
