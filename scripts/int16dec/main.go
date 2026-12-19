// Command int16dec decodes a signed codestream with DecodeInt16 and writes the
// first component as little-endian int16, sign-extended, so the gate can ask
// whether this library reads back exactly what another implementation coded.
//
//	int16dec <in.j2k|j2c|jp2> <out.raw>
//
// It prints the image size and the bit depth DecodeInt16 reports.
package main

import (
	"encoding/binary"
	"fmt"
	"os"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: int16dec <in> <out.raw>")
		os.Exit(2)
	}
	f, err := os.Open(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()
	img, err := jp2.DecodeInt16(f)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	raw := make([]byte, 2*len(img.Components[0]))
	for i, v := range img.Components[0] {
		binary.LittleEndian.PutUint16(raw[2*i:], uint16(v))
	}
	if err := os.WriteFile(os.Args[2], raw, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%dx%d depth=%d\n", img.Width, img.Height, img.BitDepth)
}
