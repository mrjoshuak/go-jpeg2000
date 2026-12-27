package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"testing"
)

// countingReader counts what is read of a file.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// headerReads are the two ways to read a header without decoding, each giving
// what it returns in words.
var headerReads = map[string]func(r io.Reader) (string, error){
	"DecodeMetadata": func(r io.Reader) (string, error) {
		m, err := DecodeMetadata(r)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%+v", *m), nil
	},
	"image.DecodeConfig": func(r io.Reader) (string, error) {
		c, format, err := image.DecodeConfig(r)
		return fmt.Sprintf("%dx%d %v %s", c.Width, c.Height, c.ColorModel, format), err
	},
}

// headersEnd is where the main header of a file ends: past the marker of its
// first SOT segment (Lsot is 10), which is what says so.
func headersEnd(t *testing.T, file []byte) int {
	t.Helper()
	at := bytes.Index(file, []byte{0xFF, 0x90, 0, 10})
	if at < 0 {
		t.Fatal("no SOT segment")
	}
	return at + 2
}

// TestHeadersAreReadFromTheStartOfAFile gives both header reads every prefix of
// files that ends in or a little past the headers. One with the headers whole
// has to give what the file does, and a shorter one is cut short. The files are
// OpenJPEG's, and one with its codestream box in each form of length: in four
// bytes, in eight, and 0 for to the end of the file (ISO/IEC 15444-1 I.4).
func TestHeadersAreReadFromTheStartOfAFile(t *testing.T) {
	files := map[string][]byte{}
	for _, name := range []string{"blocks16.j2k", "blocks16-ht.j2c", "alpha-straight.jp2", "pclr.jp2", "cmyk.jp2", "sycc.jp2"} {
		files[name] = readOracle(t, name)
	}
	jp2 := files["sycc.jp2"]
	at := bytes.Index(jp2, []byte("jp2c")) - 4
	if at < 0 {
		t.Fatal("sycc.jp2 has no codestream box")
	}
	open := append([]byte(nil), jp2...)
	binary.BigEndian.PutUint32(open[at:], 0)
	files["sycc.jp2, to the end of the file"] = open
	long := append(append([]byte(nil), jp2[:at]...), 0, 0, 0, 1, 'j', 'p', '2', 'c')
	long = binary.BigEndian.AppendUint64(long, uint64(len(jp2)-at+8))
	files["sycc.jp2, its length in eight bytes"] = append(long, jp2[at+8:]...)

	for name, file := range files {
		end := headersEnd(t, file)
		for how, read := range headerReads {
			want, err := read(bytes.NewReader(file))
			if err != nil {
				t.Errorf("%s: %s: %v", name, how, err)
				continue
			}
			for n := 12; n < min(end+40, len(file)); n++ {
				got, err := read(bytes.NewReader(file[:n]))
				if n < end {
					if err == nil {
						t.Errorf("%s: %s of the first %d bytes: no error, and the headers are %d", name, how, n, end)
						break
					}
					continue
				}
				if err != nil || got != want {
					t.Errorf("%s: %s of the first %d bytes, the headers being %d: %q and %v, want %q", name, how, n, end, got, err, want)
					break
				}
			}
			// Cut inside the main header is cut short, by name.
			if _, err := read(bytes.NewReader(file[:end-4])); !errors.Is(err, ErrTruncated) {
				t.Errorf("%s: %s inside the main header: %v, want ErrTruncated", name, how, err)
			}
		}
	}
}

// TestReadingHeadersDoesNotReadTheFile counts what each header read takes of a
// file of over a megabyte: the headers and at most two buffers of 4,096 bytes.
func TestReadingHeadersDoesNotReadTheFile(t *testing.T) {
	const side = 1100
	img := image.NewGray(image.Rect(0, 0, side, side))
	x := xorshift32(123)
	for i := range img.Pix {
		img.Pix[i] = uint8(x.next())
	}
	for _, format := range []Format{FormatJ2K, FormatJP2} {
		var buf bytes.Buffer
		if err := Encode(&buf, img, &Options{Format: format, Lossless: true, HighThroughput: true, NumResolutions: 1}); err != nil {
			t.Fatal(err)
		}
		if buf.Len() < 1<<20 {
			t.Fatalf("the file is %d bytes; it is to be over a megabyte", buf.Len())
		}
		end := headersEnd(t, buf.Bytes())
		for how, read := range headerReads {
			r := &countingReader{r: bytes.NewReader(buf.Bytes())}
			if _, err := read(r); err != nil {
				t.Errorf("format %v: %s: %v", format, how, err)
			}
			if r.n > end+2*4096 {
				t.Errorf("format %v: %s read %d of %d bytes; the headers are %d", format, how, r.n, buf.Len(), end)
			}
		}
	}
}

// TestAJPXFileIsReadToItsEndForItsHeaders: a file that does not list jp2 as
// compatible may say after its codestream that it is more than one image, and
// its metadata is refused then as its decode is.
func TestAJPXFileIsReadToItsEndForItsHeaders(t *testing.T) {
	jp2 := readOracle(t, "alpha-straight.jp2")
	// The file type box: its brand and the one entry of its list.
	jpx := append([]byte(nil), jp2...)
	at := bytes.Index(jpx, []byte("ftyp"))
	copy(jpx[at+4:], "jpx ")
	copy(jpx[at+12:], "jpx ")
	second := append(append([]byte(nil), jpx...), 0, 0, 0, 10, 'j', 'p', '2', 'c', 0xFF, 0x4F)
	for how, read := range headerReads {
		if _, err := read(bytes.NewReader(jpx)); err != nil {
			t.Errorf("%s: %v", how, err)
		}
		if _, err := read(bytes.NewReader(second)); !errors.Is(err, ErrUnsupportedFeature) {
			t.Errorf("%s of a file with a second codestream: %v, want ErrUnsupportedFeature", how, err)
		}
	}
}
