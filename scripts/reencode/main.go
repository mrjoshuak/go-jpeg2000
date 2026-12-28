// Command reencode decodes a JPEG 2000 file with this library and encodes
// what came back, lossless, at the depth the file had.
//
//	reencode <in> <out.j2k>
//
// It is the round trip a caller makes who reads a file and writes it again:
// Decode, which returns an 8-bit image or a 16-bit one whatever the file's
// depth, then Encode with Options.Precision at the depth DecodeMetadata
// reports for the first component. The gate has a reference decoder read the
// result and holds it to the samples the first file was made from, at every
// depth from 1 to 16 bits.
//
// A file of three components on one grid decodes to an image with an alpha
// channel, so what is written from it has four, the last at the depth's
// maximum.
package main

import (
	"bytes"
	"fmt"
	"os"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: reencode <in> <out.j2k>")
		os.Exit(2)
	}
	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Println("open:", err)
		os.Exit(1)
	}
	meta, err := jp2.DecodeMetadata(bytes.NewReader(data))
	if err != nil {
		fmt.Println("metadata:", err)
		os.Exit(1)
	}
	if len(meta.BitsPerComponent) == 0 {
		fmt.Println("metadata: no components")
		os.Exit(1)
	}
	img, err := jp2.Decode(bytes.NewReader(data))
	if err != nil {
		fmt.Println("decode:", err)
		os.Exit(1)
	}
	var buf bytes.Buffer
	opts := &jp2.Options{Format: jp2.FormatJ2K, Lossless: true, Precision: meta.BitsPerComponent[0]}
	if err := jp2.Encode(&buf, img, opts); err != nil {
		fmt.Println("encode:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(os.Args[2], buf.Bytes(), 0o644); err != nil {
		fmt.Println("write:", err)
		os.Exit(1)
	}
}
