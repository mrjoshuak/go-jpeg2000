package jpeg2000

import (
	"bytes"
	"errors"
	"image"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// TestEveryReaderSaysTheSameOfTheFirstBytes holds what every reader says of an
// input that ends, or whose io.Reader fails, in its first 13 bytes (record 230).
// One that failed in the first 11 was called a file cut short, and its error was
// lost. A file of no bytes was io.EOF and no more to the readers of a stream, an
// error of no kind to two of the three functions that take a slice, and cut short to
// the third.
func TestEveryReaderSaysTheSameOfTheFirstBytes(t *testing.T) {
	t.Cleanup(func() { SetDefaultTolerance(Strict) })
	type reader struct {
		name    string
		sniffed bool // by the image package, which finds the format first
		read    func(io.Reader, *Config) error
	}
	readers := []reader{
		{"Decode", false, func(r io.Reader, _ *Config) error { _, err := Decode(r); return err }},
		{"DecodeConfig", false, func(r io.Reader, c *Config) error { _, err := DecodeConfig(r, c); return err }},
		{"DecodeConfigCost", false, func(r io.Reader, c *Config) error { _, _, err := DecodeConfigCost(r, c); return err }},
		{"DecodeFloat", false, func(r io.Reader, _ *Config) error { _, err := DecodeFloat(r); return err }},
		{"DecodeFloatConfig", false, func(r io.Reader, c *Config) error { _, err := DecodeFloatConfig(r, c); return err }},
		{"DecodeHalf", false, func(r io.Reader, _ *Config) error { _, err := DecodeHalf(r); return err }},
		{"DecodeHalfConfig", false, func(r io.Reader, c *Config) error { _, err := DecodeHalfConfig(r, c); return err }},
		{"DecodeInt16", false, func(r io.Reader, _ *Config) error { _, err := DecodeInt16(r); return err }},
		{"DecodeInt16Config", false, func(r io.Reader, c *Config) error { _, err := DecodeInt16Config(r, c); return err }},
		{"DecodeMetadata", false, func(r io.Reader, _ *Config) error { _, err := DecodeMetadata(r); return err }},
		{"image.Decode", true, func(r io.Reader, _ *Config) error { _, _, err := image.Decode(r); return err }},
		{"image.DecodeConfig", true, func(r io.Reader, _ *Config) error { _, _, err := image.DecodeConfig(r); return err }},
	}

	cs := oracleFile(t, extGray)
	ht := oracleFile(t, "blocks16-ht.j2c")
	failed := errors.New("the disk is gone")
	for _, tol := range []Tolerance{Strict, Tolerant} {
		// By the default, for the readers that take no Config, and by the Config.
		SetDefaultTolerance(tol)
		for _, f := range []struct {
			name  string
			file  []byte
			known int // the bytes the image package knows it by
		}{
			{"a raw codestream", cs, 4},
			{"a JP2 file", jp2File(ftypBox("jp2 ", "jp2 "), jp2hBox(t, cs), jp2Child{"jp2c", cs}), 12},
			{"a JPH file", jp2File(ftypBox("jph ", "jph "), jp2hBox(t, ht), jp2Child{"jp2c", ht}), 12},
		} {
			for n := 0; n <= 13; n++ {
				for _, r := range readers {
					ended := r.read(bytes.NewReader(f.file[:n]), &Config{Tolerance: tol})
					fails := r.read(io.MultiReader(bytes.NewReader(f.file[:n]), iotest.ErrReader(failed)), &Config{Tolerance: tol})
					if r.sniffed && n < f.known {
						if !errors.Is(ended, image.ErrFormat) || !errors.Is(fails, image.ErrFormat) {
							t.Errorf("%s of %s, tolerance %d, %d bytes: %v at its end and %v where the reader fails; want image.ErrFormat", r.name, f.name, tol, n, ended, fails)
						}
						continue
					}
					if !errors.Is(ended, ErrTruncated) || (n == 0) != errors.Is(ended, io.EOF) && n < 12 {
						t.Errorf("%s of %s, tolerance %d, ends after %d bytes: %v; want ErrTruncated, and io.EOF for none", r.name, f.name, tol, n, ended)
					}
					if !errors.Is(fails, failed) || errors.Is(fails, ErrTruncated) {
						t.Errorf("%s of %s, tolerance %d, fails after %d bytes: %v; want the reader's error and not ErrTruncated", r.name, f.name, tol, n, fails)
					}
				}
			}
		}

		// The start of neither, which is of another format at every length.
		for _, s := range []string{"G", "GIF89a", "\x00\x00\x00\x0cjP2", "\xff\xd8\xff\xe0", "plain text."} {
			for _, r := range readers {
				ended := r.read(strings.NewReader(s), &Config{Tolerance: tol})
				if r.sniffed {
					if !errors.Is(ended, image.ErrFormat) {
						t.Errorf("%s of %q: %v, want image.ErrFormat", r.name, s, ended)
					}
					continue
				}
				if ended == nil || !strings.HasSuffix(ended.Error(), "unrecognized file format") || errors.Is(ended, io.EOF) || errors.Is(ended, ErrTruncated) {
					t.Errorf("%s of %q, tolerance %d: %v, want an unrecognized format", r.name, s, tol, ended)
				}
				if fails := r.read(io.MultiReader(strings.NewReader(s), iotest.ErrReader(failed)), &Config{Tolerance: tol}); !errors.Is(fails, failed) {
					t.Errorf("%s of %q, tolerance %d: %v, want the reader's error", r.name, s, tol, fails)
				}
			}
		}

		for name, read := range map[string]func([]byte) error{
			"BuildPacketIndex":                    func(b []byte) error { _, err := BuildPacketIndex(b); return err },
			"ExtractPackets":                      func(b []byte) error { _, err := ExtractPackets(b); return err },
			"NewProgressiveDecoderFromCodestream": func(b []byte) error { _, err := NewProgressiveDecoderFromCodestream(b); return err },
		} {
			for _, none := range [][]byte{nil, {}} {
				if err := read(none); !errors.Is(err, ErrTruncated) || !errors.Is(err, io.EOF) {
					t.Errorf("%s of no bytes, tolerance %d: %v, want ErrTruncated and io.EOF", name, tol, err)
				}
			}
		}
	}
}
