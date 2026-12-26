package jpeg2000

// Benchmarks for the pool audit's allocation questions: what a decode and an
// encode allocate per call on each block-coder path, so that a change to how
// pooled coders hand back their results can be priced.
//
//	go test -run '^$' -bench Audit -benchmem -benchtime 20x .

import (
	"bytes"
	"image"
	"testing"
)

type auditBench struct {
	name   string
	encode func() ([]byte, error)
	decode func(code []byte) error
}

func auditBenches() []auditBench {
	encInt := func(img image.Image, o Options) func() ([]byte, error) {
		return func() ([]byte, error) {
			oo := o
			var b bytes.Buffer
			err := Encode(&b, img, &oo)
			return b.Bytes(), err
		}
	}
	dec := func(code []byte) error {
		_, err := Decode(bytes.NewReader(code))
		return err
	}
	decFloat := func(code []byte) error {
		_, err := DecodeFloat(bytes.NewReader(code))
		return err
	}
	progressive := func(code []byte) error {
		_, err := auditProgressiveVariant("p", 1).run(code)
		return err
	}
	gray512 := auditGray(512, 512, 901)
	rgba256 := auditRGBA(256, 256, 902, false)
	float192 := auditFloatImage(192, 192, 3, 903)
	return []auditBench{
		{"ht-lossless/gray512/cb64",
			encInt(gray512, Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 5, NumLayers: 1}), dec},
		{"ht-lossless/rgba256/cb32",
			encInt(rgba256, Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 5, NumLayers: 1,
				HTBlockWidth: 32, HTBlockHeight: 32}), dec},
		{"ht-lossy/gray512/cb64",
			encInt(gray512, Options{Format: FormatJ2K, Quality: 80, HighThroughput: true, NumResolutions: 5, NumLayers: 1}), dec},
		{"ht-lossy/rgba256/cb64",
			encInt(rgba256, Options{Format: FormatJ2K, Quality: 80, HighThroughput: true, NumResolutions: 5, NumLayers: 1}), dec},
		{"ht-lossy/rgba256/cb64/no-wavelet",
			encInt(rgba256, Options{Format: FormatJ2K, Quality: 80, HighThroughput: true, NumResolutions: 1, NumLayers: 1}), dec},
		{"p1-lossy/rgba256/cb64",
			encInt(rgba256, Options{Format: FormatJ2K, Quality: 80, NumResolutions: 5, NumLayers: 1}), dec},
		{"p1-lossless/gray512/cb64",
			encInt(gray512, Options{Format: FormatJ2K, Lossless: true, NumResolutions: 5, NumLayers: 1,
				CodeBlockSize: image.Point{X: 6, Y: 6}}), dec},
		{"float-wide/3x192/cb64",
			func() ([]byte, error) {
				var b bytes.Buffer
				err := EncodeFloat(&b, float192, &Options{Format: FormatJ2K, NumResolutions: 4, NumLayers: 1})
				return b.Bytes(), err
			}, decFloat},
		{"progressive-ht/gray512/cb64",
			encInt(gray512, Options{Format: FormatJ2K, Lossless: true, HighThroughput: true, NumResolutions: 5, NumLayers: 1}), progressive},
	}
}

func BenchmarkAuditDecode(b *testing.B) {
	for _, bc := range auditBenches() {
		code, err := bc.encode()
		if err != nil {
			b.Fatalf("%s: %v", bc.name, err)
		}
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(code)))
			for i := 0; i < b.N; i++ {
				if err := bc.decode(code); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkAuditEncode(b *testing.B) {
	for _, bc := range auditBenches() {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := bc.encode(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
