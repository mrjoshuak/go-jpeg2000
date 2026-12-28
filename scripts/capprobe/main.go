// Command capprobe is the Go half of scripts/capabilities.py, the runner that
// grades this library against the capability inventory.
//
// The runner owns the fixtures, the oracles and the comparison. This program
// only calls the public API and reports what came back, so that a grade in the
// inventory is a statement about what a caller of this package gets:
//
//	capprobe decode <in> <stem> [api=planes|image|int16|half|progressive]
//	                [reduce=N] [layers=N] [area=x0,y0,x1,y1] [bits=1] [openjpeg=1]
//	capprobe encode <out> <kind> <width> <height> <stem> [Option=value ...]
//	capprobe meta   <in>
//	capprobe index  <in> [region=x0,y0,x1,y1]
//	capprobe api
//
// Samples cross in both directions as one file per component, <stem>.<n>.i32,
// holding little-endian int32 in row order. decode writes them; encode reads
// them. With bits=1 a decoded float sample is written as its IEEE 754 bit
// pattern, which is how a float fixture is compared: -0 and +0 are different
// samples, and so are two NaNs with different payloads. openjpeg=1 sets
// Config.MatchOpenJPEG.
//
// Every invocation prints one line of JSON. A refusal by the library is a
// result, not a failure of this program: {"ok":false,"error":"..."} with exit
// status 0, and "unsupported":true when the error wraps ErrUnsupportedFeature. A panic inside the library is reported the same way with
// "panic":true, because a decoder that panics on a legal file has to be
// graded, not hidden behind a crashed probe.
//
// An encode option is named as the Options field is, and set by reflection, so
// a field that has been removed is reported as {"nofield":"Name"} and the
// runner grades it "not offered" instead of failing to build.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"

	jp2 "github.com/mrjoshuak/go-jpeg2000"
)

// result is the one line every invocation prints.
type result struct {
	OK          bool            `json:"ok"`
	Error       string          `json:"error,omitempty"`
	Panic       bool            `json:"panic,omitempty"`
	Unsupported bool            `json:"unsupported,omitempty"`
	NoField     string          `json:"nofield,omitempty"`
	API         string          `json:"api,omitempty"`
	Type        string          `json:"type,omitempty"`
	Width       int             `json:"width,omitempty"`
	Height      int             `json:"height,omitempty"`
	Components  int             `json:"components,omitempty"`
	Depth       int             `json:"depth,omitempty"`
	Signed      bool            `json:"signed,omitempty"`
	Bytes       int             `json:"bytes,omitempty"`
	Cost        *jp2.DecodeCost `json:"cost,omitempty"`
	Meta        map[string]any  `json:"meta,omitempty"`
	Index       map[string]any  `json:"index,omitempty"`
	Names       []string        `json:"names,omitempty"`
}

func emit(r result) {
	out, err := json.Marshal(r)
	if err != nil {
		fmt.Printf("{\"ok\":false,\"error\":%q}\n", err.Error())
		return
	}
	fmt.Println(string(out))
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: capprobe decode|encode|meta|index|api ... (see the comment at the top of scripts/capprobe/main.go)")
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var r result
	func() {
		defer func() {
			if p := recover(); p != nil {
				r = result{Error: fmt.Sprint(p), Panic: true}
			}
		}()
		switch os.Args[1] {
		case "decode":
			if len(os.Args) < 4 {
				usage()
			}
			r = decode(os.Args[2], os.Args[3], os.Args[4:])
		case "encode":
			if len(os.Args) < 7 {
				usage()
			}
			r = encode(os.Args[2], os.Args[3], os.Args[4], os.Args[5], os.Args[6], os.Args[7:])
		case "meta":
			if len(os.Args) < 3 {
				usage()
			}
			r = meta(os.Args[2])
		case "index":
			if len(os.Args) < 3 {
				usage()
			}
			r = index(os.Args[2], os.Args[3:])
		case "api":
			r = apiNames()
		default:
			usage()
		}
	}()
	emit(r)
}

// settings splits key=value arguments.
func settings(args []string) (map[string]string, error) {
	m := map[string]string{}
	for _, a := range args {
		k, v, found := strings.Cut(a, "=")
		if !found {
			return nil, fmt.Errorf("argument %q is not key=value", a)
		}
		m[k] = v
	}
	return m, nil
}

func ints(s string, n int) ([]int, error) {
	parts := strings.Split(s, ",")
	if len(parts) != n {
		return nil, fmt.Errorf("%q: want %d comma-separated integers", s, n)
	}
	out := make([]int, n)
	for i, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return nil, fmt.Errorf("%q: %v", s, err)
		}
		out[i] = v
	}
	return out, nil
}

func writePlane(stem string, n int, samples []int32) error {
	buf := make([]byte, 4*len(samples))
	for i, v := range samples {
		binary.LittleEndian.PutUint32(buf[4*i:], uint32(v))
	}
	return os.WriteFile(fmt.Sprintf("%s.%d.i32", stem, n), buf, 0o644)
}

func readPlane(stem string, n, want int) ([]int32, error) {
	raw, err := os.ReadFile(fmt.Sprintf("%s.%d.i32", stem, n))
	if err != nil {
		return nil, err
	}
	if len(raw) != 4*want {
		return nil, fmt.Errorf("%s.%d.i32 holds %d samples, want %d", stem, n, len(raw)/4, want)
	}
	out := make([]int32, want)
	for i := range out {
		out[i] = int32(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	return out, nil
}

// fail reports a refusal, and whether it is the one the package makes for a
// well-formed file that uses something it does not implement.
func fail(err error) result {
	return result{Error: err.Error(), Unsupported: errors.Is(err, jp2.ErrUnsupportedFeature)}
}

// decode reads a file through one of the package's decode entry points and
// writes every component it returns.
func decode(in, stem string, args []string) result {
	set, err := settings(args)
	if err != nil {
		return fail(err)
	}
	data, err := os.ReadFile(in)
	if err != nil {
		return fail(err)
	}
	var cfg *jp2.Config
	if set["reduce"] != "" || set["layers"] != "" || set["area"] != "" || set["openjpeg"] != "" {
		cfg = &jp2.Config{MatchOpenJPEG: set["openjpeg"] == "1"}
		if v := set["reduce"]; v != "" {
			if cfg.ReduceResolution, err = strconv.Atoi(v); err != nil {
				return fail(err)
			}
		}
		if v := set["layers"]; v != "" {
			if cfg.QualityLayers, err = strconv.Atoi(v); err != nil {
				return fail(err)
			}
		}
		if v := set["area"]; v != "" {
			a, err := ints(v, 4)
			if err != nil {
				return fail(err)
			}
			rect := image.Rect(a[0], a[1], a[2], a[3])
			cfg.DecodeArea = &rect
		}
	}
	api := set["api"]
	if api == "" {
		api = "planes"
	}
	r := result{OK: true, API: api}
	var planes [][]int32
	switch api {
	case "planes":
		img, err := jp2.DecodeFloatConfig(bytes.NewReader(data), cfg)
		if err != nil {
			return fail(err)
		}
		r.Width, r.Height, r.Depth, r.Signed = img.Width, img.Height, img.BitDepth, img.Signed
		cost := img.Cost
		r.Cost = &cost
		for _, comp := range img.Components {
			p := make([]int32, len(comp))
			for i, v := range comp {
				if set["bits"] == "1" {
					p[i] = int32(math.Float32bits(v))
				} else {
					p[i] = int32(v)
				}
			}
			planes = append(planes, p)
		}
	case "image":
		img, cost, err := jp2.DecodeConfigCost(bytes.NewReader(data), cfg)
		if err != nil {
			return fail(err)
		}
		r.Cost = &cost
		r.Type = fmt.Sprintf("%T", img)
		b := img.Bounds()
		r.Width, r.Height = b.Dx(), b.Dy()
		planes, r.Depth = imagePlanes(img)
	case "int16":
		img, err := jp2.DecodeInt16Config(bytes.NewReader(data), cfg)
		if err != nil {
			return fail(err)
		}
		r.Width, r.Height, r.Depth, r.Signed = img.Width, img.Height, img.BitDepth, true
		for _, comp := range img.Components {
			p := make([]int32, len(comp))
			for i, v := range comp {
				p[i] = int32(v)
			}
			planes = append(planes, p)
		}
	case "half":
		img, err := jp2.DecodeHalfConfig(bytes.NewReader(data), cfg)
		if err != nil {
			return fail(err)
		}
		r.Width, r.Height, r.Depth = img.Width, img.Height, 16
		for _, comp := range img.Components {
			p := make([]int32, len(comp))
			for i, v := range comp {
				p[i] = int32(v)
			}
			planes = append(planes, p)
		}
	case "progressive":
		// Every packet the codestream holds, fed in the order the index
		// lists them, or only those of the first layers when layers=N.
		packets, err := jp2.ExtractPackets(data)
		if err != nil {
			return fail(fmt.Errorf("ExtractPackets: %w", err))
		}
		dec, err := jp2.NewProgressiveDecoderFromCodestream(data)
		if err != nil {
			return fail(fmt.Errorf("NewProgressiveDecoderFromCodestream: %w", err))
		}
		limit := 0
		if cfg != nil {
			limit = cfg.QualityLayers
		}
		for _, p := range packets {
			if limit > 0 && int(p.Address.Layer) >= limit {
				continue
			}
			if err := dec.FeedPacket(p); err != nil {
				return fail(fmt.Errorf("FeedPacket: %w", err))
			}
		}
		img, err := dec.Reconstruct()
		if err != nil {
			return fail(fmt.Errorf("Reconstruct: %w", err))
		}
		r.Width, r.Height, r.Depth, r.Signed = img.Width, img.Height, img.BitDepth, img.Signed
		for _, comp := range img.Components {
			p := make([]int32, len(comp))
			for i, v := range comp {
				// Reconstruct returns coefficients as floats; a sample is
				// the nearest integer.
				p[i] = int32(math.Floor(float64(v) + 0.5))
			}
			planes = append(planes, p)
		}
	default:
		return fail(fmt.Errorf("unknown api %q", api))
	}
	r.Components = len(planes)
	for n, p := range planes {
		if err := writePlane(stem, n, p); err != nil {
			return fail(err)
		}
	}
	return r
}

// imagePlanes returns the stored channels of a standard-library image, at the
// width they are stored in, and that width in bits. The alpha channel is
// returned as stored: unpremultiplied for the NRGBA types, premultiplied for
// the RGBA types, which is the distinction the caller is asking about.
func imagePlanes(img image.Image) ([][]int32, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	mk := func(n int) [][]int32 {
		p := make([][]int32, n)
		for i := range p {
			p[i] = make([]int32, w*h)
		}
		return p
	}
	switch m := img.(type) {
	case *image.Gray:
		p := mk(1)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				p[0][y*w+x] = int32(m.GrayAt(b.Min.X+x, b.Min.Y+y).Y)
			}
		}
		return p, 8
	case *image.Gray16:
		p := mk(1)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				p[0][y*w+x] = int32(m.Gray16At(b.Min.X+x, b.Min.Y+y).Y)
			}
		}
		return p, 16
	case *image.RGBA:
		p := mk(4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := m.RGBAAt(b.Min.X+x, b.Min.Y+y)
				i := y*w + x
				p[0][i], p[1][i], p[2][i], p[3][i] = int32(c.R), int32(c.G), int32(c.B), int32(c.A)
			}
		}
		return p, 8
	case *image.NRGBA:
		p := mk(4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := m.NRGBAAt(b.Min.X+x, b.Min.Y+y)
				i := y*w + x
				p[0][i], p[1][i], p[2][i], p[3][i] = int32(c.R), int32(c.G), int32(c.B), int32(c.A)
			}
		}
		return p, 8
	case *image.RGBA64:
		p := mk(4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := m.RGBA64At(b.Min.X+x, b.Min.Y+y)
				i := y*w + x
				p[0][i], p[1][i], p[2][i], p[3][i] = int32(c.R), int32(c.G), int32(c.B), int32(c.A)
			}
		}
		return p, 16
	case *image.NRGBA64:
		p := mk(4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := m.NRGBA64At(b.Min.X+x, b.Min.Y+y)
				i := y*w + x
				p[0][i], p[1][i], p[2][i], p[3][i] = int32(c.R), int32(c.G), int32(c.B), int32(c.A)
			}
		}
		return p, 16
	case *image.CMYK:
		// The RGB its color model gives, at 8 bits and opaque: what an
		// oracle's decode of a CMYK file is. The stored samples are the
		// file's, which TestCMYKDecodesAsImageCMYK holds.
		p := mk(4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				r, g, bl, _ := m.At(b.Min.X+x, b.Min.Y+y).RGBA()
				i := y*w + x
				p[0][i], p[1][i], p[2][i], p[3][i] = int32(r>>8), int32(g>>8), int32(bl>>8), 255
			}
		}
		return p, 8
	case *image.YCbCr:
		// The RGB its color model gives, at 8 bits and opaque, as for the
		// CMYK: what an oracle's decode of an sYCC file is. The stored
		// samples are the file's, which
		// TestOpenJPEGReturnsThePlanesOfAnSYCCFile holds.
		p := mk(4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := m.YCbCrAt(b.Min.X+x, b.Min.Y+y)
				r, g, bl := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
				i := y*w + x
				p[0][i], p[1][i], p[2][i], p[3][i] = int32(r), int32(g), int32(bl), 255
			}
		}
		return p, 8
	case *image.NYCbCrA:
		// The same, with the alpha as it is stored, which is straight.
		p := mk(4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := m.NYCbCrAAt(b.Min.X+x, b.Min.Y+y)
				r, g, bl := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
				i := y*w + x
				p[0][i], p[1][i], p[2][i], p[3][i] = int32(r), int32(g), int32(bl), int32(c.A)
			}
		}
		return p, 8
	}
	// Anything else through the color model, as 16-bit premultiplied RGBA.
	p := mk(4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := y*w + x
			p[0][i], p[1][i], p[2][i], p[3][i] = int32(r), int32(g), int32(bl), int32(a)
		}
	}
	return p, 16
}

// named holds the package's exported constants by name, so an inventory row
// can say ProgressionOrder=RPCL and not 2. A constant that is removed stops
// this program compiling, which is the loud outcome wanted.
var named = map[string]any{
	"FormatJ2K": jp2.FormatJ2K, "FormatJP2": jp2.FormatJP2, "FormatJPX": jp2.FormatJPX,
	"LRCP": jp2.LRCP, "RLCP": jp2.RLCP, "RPCL": jp2.RPCL, "PCRL": jp2.PCRL, "CPRL": jp2.CPRL,
	"ProfileNone": jp2.ProfileNone, "ProfilePart2": jp2.ProfilePart2,
	"ProfileCinema2K": jp2.ProfileCinema2K, "ProfileCinema4K": jp2.ProfileCinema4K,
	"ProfileCinemaS2K": jp2.ProfileCinemaS2K, "ProfileCinemaS4K": jp2.ProfileCinemaS4K,
	"ProfileCinemaSLTE":      jp2.ProfileCinemaSLTE,
	"ProfileBroadcastSingle": jp2.ProfileBroadcastSingle, "ProfileBroadcastMulti": jp2.ProfileBroadcastMulti,
	"ProfileIMF2K": jp2.ProfileIMF2K, "ProfileIMF4K": jp2.ProfileIMF4K, "ProfileIMF8K": jp2.ProfileIMF8K,
	"ColorSpaceUnknown": jp2.ColorSpaceUnknown, "ColorSpaceUnspecified": jp2.ColorSpaceUnspecified,
	"ColorSpaceSRGB": jp2.ColorSpaceSRGB, "ColorSpaceGray": jp2.ColorSpaceGray,
	"ColorSpaceSYCC": jp2.ColorSpaceSYCC, "ColorSpaceEYCC": jp2.ColorSpaceEYCC,
	"ColorSpaceCMYK": jp2.ColorSpaceCMYK, "ColorSpaceBilevel": jp2.ColorSpaceBilevel,
	"ColorSpaceYCbCr2": jp2.ColorSpaceYCbCr2, "ColorSpaceYCbCr3": jp2.ColorSpaceYCbCr3,
	"ColorSpacePhotoYCC": jp2.ColorSpacePhotoYCC, "ColorSpaceCMY": jp2.ColorSpaceCMY,
	"ColorSpaceYCCK": jp2.ColorSpaceYCCK, "ColorSpaceCIELab": jp2.ColorSpaceCIELab,
	"ColorSpaceCIEJab": jp2.ColorSpaceCIEJab, "ColorSpaceESRGB": jp2.ColorSpaceESRGB,
	"ColorSpaceROMMRGB": jp2.ColorSpaceROMMRGB, "ColorSpaceYPbPr60": jp2.ColorSpaceYPbPr60,
	"ColorSpaceYPbPr50": jp2.ColorSpaceYPbPr50,
}

// apiNames lists the constants this program can set by name, for the runner's
// check that the inventory names every one of them.
func apiNames() result {
	names := make([]string, 0, len(named))
	for n := range named {
		names = append(names, n)
	}
	sort.Strings(names)
	return result{OK: true, Names: names}
}

func points(s string) ([]image.Point, error) {
	var out []image.Point
	for _, part := range strings.Split(s, "/") {
		v, err := ints(part, 2)
		if err != nil {
			return nil, err
		}
		out = append(out, image.Point{X: v[0], Y: v[1]})
	}
	return out, nil
}

// setOption sets one Options field from its text form.
func setOption(o *jp2.Options, key, val string) (nofield bool, err error) {
	f := reflect.ValueOf(o).Elem().FieldByName(key)
	if !f.IsValid() {
		return true, nil
	}
	if c, found := named[val]; found {
		cv := reflect.ValueOf(c)
		if cv.Type() != f.Type() {
			return false, fmt.Errorf("%s: %s is a %s, the field is a %s", key, val, cv.Type(), f.Type())
		}
		f.Set(cv)
		return false, nil
	}
	switch f.Interface().(type) {
	case bool:
		b, err := strconv.ParseBool(val)
		if err != nil {
			return false, fmt.Errorf("%s: %v", key, err)
		}
		f.SetBool(b)
	case string:
		f.SetString(val)
	case float64:
		v, err := strconv.ParseFloat(val, 64)
		if err != nil {
			return false, fmt.Errorf("%s: %v", key, err)
		}
		f.SetFloat(v)
	case image.Point:
		v, err := ints(val, 2)
		if err != nil {
			return false, fmt.Errorf("%s: %v", key, err)
		}
		f.Set(reflect.ValueOf(image.Point{X: v[0], Y: v[1]}))
	case []image.Point:
		v, err := points(val)
		if err != nil {
			return false, fmt.Errorf("%s: %v", key, err)
		}
		f.Set(reflect.ValueOf(v))
	case []jp2.PrecinctSize:
		v, err := points(val)
		if err != nil {
			return false, fmt.Errorf("%s: %v", key, err)
		}
		sizes := make([]jp2.PrecinctSize, len(v))
		for i, p := range v {
			sizes[i] = jp2.PrecinctSize{WidthExp: uint8(p.X), HeightExp: uint8(p.Y)}
		}
		f.Set(reflect.ValueOf(sizes))
	case []byte:
		raw, err := hex.DecodeString(val)
		if err != nil {
			return false, fmt.Errorf("%s: %v", key, err)
		}
		f.SetBytes(raw)
	default:
		switch f.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			v, err := strconv.ParseInt(val, 0, 64)
			if err != nil {
				return false, fmt.Errorf("%s: %v", key, err)
			}
			f.SetInt(v)
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			v, err := strconv.ParseUint(val, 0, 64)
			if err != nil {
				return false, fmt.Errorf("%s: %v", key, err)
			}
			f.SetUint(v)
		default:
			return false, fmt.Errorf("%s: capprobe cannot set a field of type %s", key, f.Type())
		}
	}
	return false, nil
}

// palette is the fixed palette of the paletted fixture. The runner computes
// the same entries to know what color each index stands for.
func palette() color.Palette {
	p := make(color.Palette, 256)
	for i := range p {
		p[i] = color.RGBA{R: uint8(i * 7), G: uint8(i * 13), B: uint8(255 - i), A: 255}
	}
	return p
}

// clearPalette is palette with an alpha that is never 0, stored straight, for
// every other entry: what image/png returns for a tRNS chunk with no zero.
func clearPalette() color.Palette {
	p := palette()
	for i := 0; i < len(p); i += 2 {
		c := p[i].(color.RGBA)
		p[i] = color.NRGBA{R: c.R, G: c.G, B: c.B, A: uint8(i/2 + 1)}
	}
	return p
}

// deepPalette is a palette of 16-bit colors.
func deepPalette() color.Palette {
	p := make(color.Palette, 256)
	for i := range p {
		p[i] = color.RGBA64{R: uint16(i * 251), G: uint16(i * 13), B: uint16(65535 - i), A: 65535}
	}
	return p
}

// ownImage is an image of a type the package under test does not know, which
// it can read only through ColorModel, Bounds and At.
type ownImage struct {
	model color.Model
	rect  image.Rectangle
	at    func(i int) color.Color
}

func (m ownImage) ColorModel() color.Model { return m.model }
func (m ownImage) Bounds() image.Rectangle { return m.rect }
func (m ownImage) At(x, y int) color.Color { return m.at(y*m.rect.Dx() + x) }

// opaqueDeep is a 16-bit color with no alpha, and opaqueDeepModel its model.
type opaqueDeep [3]uint16

func (c opaqueDeep) RGBA() (r, g, b, a uint32) {
	return uint32(c[0]), uint32(c[1]), uint32(c[2]), 65535
}

var opaqueDeepModel = color.ModelFunc(func(c color.Color) color.Color {
	r, g, b, _ := c.RGBA()
	return opaqueDeep{uint16(r), uint16(g), uint16(b)}
})

// encode builds an image of the named kind from the runner's sample files and
// writes it with the entry point that kind belongs to.
func encode(out, kind, ws, hs, stem string, args []string) result {
	w, err1 := strconv.Atoi(ws)
	h, err2 := strconv.Atoi(hs)
	if err1 != nil || err2 != nil || w < 1 || h < 1 {
		return fail(fmt.Errorf("bad size %sx%s", ws, hs))
	}
	set, err := settings(args)
	if err != nil {
		return fail(err)
	}
	opts := jp2.DefaultOptions()
	opts.Format = jp2.FormatJ2K
	depth := 0
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		// BitDepth belongs to Int16Image, not to Options.
		if k == "Int16Image.BitDepth" {
			if depth, err = strconv.Atoi(set[k]); err != nil {
				return fail(err)
			}
			continue
		}
		nofield, err := setOption(opts, k, set[k])
		if err != nil {
			return fail(err)
		}
		if nofield {
			return result{NoField: k, Error: "Options has no field " + k}
		}
	}
	plane := func(n, count int) []int32 {
		p, perr := readPlane(stem, n, count)
		if perr != nil && err == nil {
			err = perr
		}
		if p == nil {
			p = make([]int32, count)
		}
		return p
	}
	var buf bytes.Buffer
	rect := image.Rect(0, 0, w, h)
	n := w * h
	switch kind {
	case "gray8":
		img := image.NewGray(rect)
		for i, v := range plane(0, n) {
			img.Pix[i] = uint8(v)
		}
		if err == nil {
			err = jp2.Encode(&buf, img, opts)
		}
	case "gray16":
		img := image.NewGray16(rect)
		for i, v := range plane(0, n) {
			img.Pix[2*i], img.Pix[2*i+1] = uint8(v>>8), uint8(v)
		}
		if err == nil {
			err = jp2.Encode(&buf, img, opts)
		}
	case "rgba8", "nrgba8":
		r, g, b, a := plane(0, n), plane(1, n), plane(2, n), plane(3, n)
		pix := make([]uint8, 4*n)
		for i := 0; i < n; i++ {
			pix[4*i], pix[4*i+1], pix[4*i+2], pix[4*i+3] = uint8(r[i]), uint8(g[i]), uint8(b[i]), uint8(a[i])
		}
		var img image.Image = &image.RGBA{Pix: pix, Stride: 4 * w, Rect: rect}
		if kind == "nrgba8" {
			img = &image.NRGBA{Pix: pix, Stride: 4 * w, Rect: rect}
		}
		if err == nil {
			err = jp2.Encode(&buf, img, opts)
		}
	case "rgba64", "nrgba64":
		r, g, b, a := plane(0, n), plane(1, n), plane(2, n), plane(3, n)
		pix := make([]uint8, 8*n)
		for i := 0; i < n; i++ {
			for k, v := range []int32{r[i], g[i], b[i], a[i]} {
				pix[8*i+2*k], pix[8*i+2*k+1] = uint8(v>>8), uint8(v)
			}
		}
		var img image.Image = &image.RGBA64{Pix: pix, Stride: 8 * w, Rect: rect}
		if kind == "nrgba64" {
			img = &image.NRGBA64{Pix: pix, Stride: 8 * w, Rect: rect}
		}
		if err == nil {
			err = jp2.Encode(&buf, img, opts)
		}
	case "ycbcr444", "ycbcr420":
		ratio := image.YCbCrSubsampleRatio444
		cw, ch := w, h
		if kind == "ycbcr420" {
			ratio = image.YCbCrSubsampleRatio420
			cw, ch = (w+1)/2, (h+1)/2
		}
		img := image.NewYCbCr(rect, ratio)
		for i, v := range plane(0, n) {
			img.Y[i] = uint8(v)
		}
		cb, cr := plane(1, cw*ch), plane(2, cw*ch)
		for i := range cb {
			img.Cb[i], img.Cr[i] = uint8(cb[i]), uint8(cr[i])
		}
		if err == nil {
			err = jp2.Encode(&buf, img, opts)
		}
	case "owngray16", "ownrgb16":
		p := [][]int32{plane(0, n)}
		img := ownImage{color.Gray16Model, rect, func(i int) color.Color { return color.Gray16{Y: uint16(p[0][i])} }}
		if kind == "ownrgb16" {
			p = append(p, plane(1, n), plane(2, n))
			img.model = opaqueDeepModel
			img.at = func(i int) color.Color { return opaqueDeep{uint16(p[0][i]), uint16(p[1][i]), uint16(p[2][i])} }
		}
		if err == nil {
			err = jp2.Encode(&buf, img, opts)
		}
	case "alpha16":
		img := image.NewAlpha16(rect)
		for i, v := range plane(0, n) {
			img.Pix[2*i], img.Pix[2*i+1] = uint8(v>>8), uint8(v)
		}
		if err == nil {
			err = jp2.Encode(&buf, img, opts)
		}
	case "cmyk":
		img := image.NewCMYK(rect)
		for c := 0; c < 4; c++ {
			for i, v := range plane(c, n) {
				img.Pix[4*i+c] = uint8(v)
			}
		}
		if err == nil {
			err = jp2.Encode(&buf, img, opts)
		}
	case "paletted", "palettedalpha", "paletted16":
		img := image.NewPaletted(rect, palette())
		switch kind {
		case "palettedalpha":
			img.Palette = clearPalette()
		case "paletted16":
			img.Palette = deepPalette()
		}
		for i, v := range plane(0, n) {
			img.Pix[i] = uint8(v)
		}
		if err == nil {
			err = jp2.Encode(&buf, img, opts)
		}
	case "float1", "float3":
		nc := int(kind[5] - '0')
		img := &jp2.FloatImage{Width: w, Height: h}
		for c := 0; c < nc; c++ {
			comp := make([]float32, n)
			for i, v := range plane(c, n) {
				comp[i] = math.Float32frombits(uint32(v))
			}
			img.Components = append(img.Components, comp)
		}
		if err == nil {
			err = jp2.EncodeFloat(&buf, img, opts)
		}
	case "half1", "half3":
		nc := int(kind[4] - '0')
		img := &jp2.HalfImage{Width: w, Height: h}
		for c := 0; c < nc; c++ {
			comp := make([]uint16, n)
			for i, v := range plane(c, n) {
				comp[i] = uint16(v)
			}
			img.Components = append(img.Components, comp)
		}
		if err == nil {
			err = jp2.EncodeHalf(&buf, img, opts)
		}
	case "int16x1", "int16x3":
		nc := int(kind[6] - '0')
		img := &jp2.Int16Image{Width: w, Height: h, BitDepth: depth}
		for c := 0; c < nc; c++ {
			comp := make([]int16, n)
			for i, v := range plane(c, n) {
				comp[i] = int16(v)
			}
			img.Components = append(img.Components, comp)
		}
		if err == nil {
			err = jp2.EncodeInt16(&buf, img, opts)
		}
	default:
		return fail(fmt.Errorf("unknown image kind %q", kind))
	}
	if err != nil {
		return fail(err)
	}
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		return fail(err)
	}
	return result{OK: true, Bytes: buf.Len()}
}

// meta reports what DecodeMetadata returns, field by field.
func meta(in string) result {
	data, err := os.ReadFile(in)
	if err != nil {
		return fail(err)
	}
	m, err := jp2.DecodeMetadata(bytes.NewReader(data))
	if err != nil {
		return fail(err)
	}
	out := map[string]any{}
	v := reflect.ValueOf(*m)
	for i := 0; i < v.NumField(); i++ {
		name := v.Type().Field(i).Name
		switch f := v.Field(i).Interface().(type) {
		case []byte:
			// A profile is reported by its length and a digest-free
			// prefix; the runner only needs to know it arrived whole.
			out[name+"Len"] = len(f)
			out[name+"Hex"] = hex.EncodeToString(f[:min(len(f), 16)])
		case jp2.Format:
			out[name] = f.String()
		default:
			out[name] = f
		}
	}
	return result{OK: true, Meta: out}
}

// index reports what the packet index and the packet extractor find.
func index(in string, args []string) result {
	set, err := settings(args)
	if err != nil {
		return fail(err)
	}
	data, err := os.ReadFile(in)
	if err != nil {
		return fail(err)
	}
	idx, err := jp2.BuildPacketIndex(data)
	if err != nil {
		return fail(fmt.Errorf("BuildPacketIndex: %w", err))
	}
	read, total, fromPLT := idx.IndexCost()
	out := map[string]any{"packets": idx.Len(), "read": read, "total": total, "fromPLT": fromPLT}
	// Every packet the index names has to be where it says, and the ranges
	// must not overlap: their lengths can then be compared with what another
	// implementation's PLT markers say.
	addrs := idx.AllAddresses()
	lengths := make([]int, 0, len(addrs))
	offsets := make([]int, 0, len(addrs))
	covered := 0
	for _, a := range addrs {
		rng, found := idx.Range(a)
		if !found {
			return fail(fmt.Errorf("Range: no range for %+v, which AllAddresses lists", a))
		}
		pkt, err := idx.GetPacket(a)
		if err != nil {
			return fail(fmt.Errorf("GetPacket: %w", err))
		}
		if len(pkt) != rng.Length || !bytes.Equal(pkt, data[rng.Offset:rng.Offset+rng.Length]) {
			return fail(fmt.Errorf("GetPacket and Range disagree for %+v", a))
		}
		lengths = append(lengths, rng.Length)
		offsets = append(offsets, rng.Offset)
		covered += rng.Length
	}
	out["lengths"] = lengths
	out["offsets"] = offsets
	out["covered"] = covered
	packets, err := jp2.ExtractPackets(data)
	if err != nil {
		return fail(fmt.Errorf("ExtractPackets: %w", err))
	}
	out["extracted"] = len(packets)
	if v := set["region"]; v != "" {
		a, err := ints(v, 4)
		if err != nil {
			return fail(err)
		}
		sel := idx.PacketsForRegion(a[0], a[1], a[2], a[3], -1)
		bytesSel := 0
		for _, addr := range sel {
			if rng, found := idx.Range(addr); found {
				bytesSel += rng.Length
			}
		}
		out["regionPackets"] = len(sel)
		out["regionBytes"] = bytesSel
	}
	return result{OK: true, Index: out}
}
