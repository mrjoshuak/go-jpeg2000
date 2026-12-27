package jpeg2000

// What a JP2 file's palette, component mapping and channel definition boxes
// make of the codestream's components, for a decode that returns an
// image.Image (ITU-T T.800 I.5.3.4 to I.5.3.6).
//
// The components of the codestream are not yet the image. A palette box with
// its component mapping box turns a component of indices into as many
// channels as the palette has columns, and may pass other components through
// as they are. A channel definition box then says which channel is which
// color of the colorspace and which is an opacity, straight or premultiplied.
// OpenJPEG applies them in that order (opj_jp2_apply_pclr, then
// opj_jp2_apply_cdef), and so does this: palette, channel order, colorspace,
// and then the Go type that holds what the file says, which for an opacity is
// image.NRGBA where it is straight and image.RGBA where it is premultiplied.
//
// Until this file existed none of the three boxes was read. An indexed file
// came back as its indices in gray, channels stored in another order came back
// in that order, and a straight opacity came back as if premultiplied, each
// with a nil error. Whatever here cannot be applied as the file says is
// refused: a malformed box with an error that names it, and a combination no
// image type of the standard library holds with one that wraps
// ErrUnsupportedFeature.
//
// The entry points that return components (DecodeFloat, DecodeInt16,
// DecodeHalf) return the codestream's, and none of this applies to them.

import (
	"fmt"
	"image"
	"image/color"

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
)

// channelSource is where one channel of the image comes from: a component of
// the codestream, as it is or through a column of the palette.
type channelSource struct {
	comp   int
	column int // the palette column, or -1 for the component as it is
}

// channelPlan is what a decode to an image.Image builds from the codestream's
// components. It is made before anything is decoded, so that what cannot be
// returned is refused before the work.
type channelPlan struct {
	// sources is the image's channels in the order the image holds them:
	// the colors in the order of the colorspace, then the opacity if any.
	sources []channelSource
	palette *box.PaletteBox
	// opacity is the channel definition's type for the opacity channel,
	// box.ChannelOpacity or box.ChannelPremultiplied, and 0 when the box
	// names none. A fourth channel of a file with no channel definition box
	// is returned as premultiplied, as it always has been, and is 0 here.
	opacity uint16
	// cmyk is a file whose colorspace is CMYK: its four channels are
	// returned as they are, in an image.CMYK.
	cmyk bool
	// precision is the depth of every channel, which an image of the
	// standard library holds at one depth. Every component is unsigned:
	// checkImageComponents refuses a signed one before the plan is made.
	precision int
}

// planChannels reads the three boxes against a codestream of numComp
// components, and refuses what cannot be returned as an image.Image. It
// reads headers only, so Decode asks before the cut is looked at, and
// image.DecodeConfig asks the same. matchOpenJPEG is Config.MatchOpenJPEG,
// under which a colorspace OpenJPEG returns as stored is not refused.
func (d *decoder) planChannels(numComp int, matchOpenJPEG bool) (*channelPlan, error) {
	// YCCK (EnumCS 13) is not among the colorspaces T.800 defines for a JP2
	// file (Table I.10), and OpenJPEG converts none: there is nothing to hold
	// a conversion to RGB to, and its four channels as they are would come
	// back with K as the alpha. Every decode to an image.Image comes here
	// first, so it is refused whatever its channels are, and with
	// Config.MatchOpenJPEG too: OpenJPEG returns the four components as
	// stored, and no image type holds them as what they are, image.CMYK
	// calling them C, M, Y and K and image.NRGBA making K an alpha.
	if d.getColorSpace() == ColorSpaceYCCK {
		return nil, unsupportedf("YCCK (EnumCS 13) as an image.Image, whose conversion to RGB neither " +
			"T.800 nor OpenJPEG defines")
	}
	sources, pal, err := d.mappedChannels(numComp)
	if err != nil {
		return nil, err
	}
	order, colors, opacity, err := d.definedChannels(len(sources))
	if err != nil {
		return nil, err
	}
	p := &channelPlan{palette: pal, opacity: opacity, cmyk: d.getColorSpace() == ColorSpaceCMYK}
	for _, ch := range order {
		p.sources = append(p.sources, sources[ch])
	}
	if err := p.checkDepths(d); err != nil {
		return nil, err
	}
	if err := p.checkShape(colors, d.jp2Header != nil && len(d.jp2Header.ChannelDef) > 0); err != nil {
		return nil, err
	}
	// The colorspace converts the channels, at their depth, which a palette
	// gives and not the component of its indices.
	if err := d.checkConversion(len(p.sources), p.precision, matchOpenJPEG); err != nil {
		return nil, err
	}
	return p, nil
}

// checkCount refuses a count of channels no image type holds: an image.Image
// is one, three or four.
func (p *channelPlan) checkCount() error {
	return imageComponentCount(len(p.sources))
}

// checkBudget refuses a plan whose channels, with the numComp component
// planes of width by height they are made from, would hold more samples than
// a decode may: a channel through the palette is a plane of its own.
func (p *channelPlan) checkBudget(numComp, width, height, limit int) error {
	planes := numComp
	for _, s := range p.sources {
		if s.column >= 0 {
			planes++
		}
	}
	if planes > limit/(width*height) {
		return fmt.Errorf("jpeg2000: %d component planes and %d palette channels of %dx%d need more than "+
			"the %d samples a decode may hold", numComp, planes-numComp, width, height, limit)
	}
	return nil
}

// colorModel is the model of the image channelImage returns for the plan,
// which image.DecodeConfig reports.
func (p *channelPlan) colorModel() color.Model {
	if p.cmyk {
		return color.CMYKModel
	}
	m := imageColorModel(len(p.sources), p.precision)
	switch {
	case p.opacity != box.ChannelOpacity:
		return m
	case m == color.RGBA64Model:
		return color.NRGBA64Model
	}
	return color.NRGBAModel
}

// mappedChannels returns the channels the palette and component mapping
// boxes make of numComp components, or the components themselves when the
// file has neither.
func (d *decoder) mappedChannels(numComp int) ([]channelSource, *box.PaletteBox, error) {
	h := d.jp2Header
	if h == nil || len(h.Palette)+len(h.ComponentMap) == 0 {
		src := make([]channelSource, numComp)
		for c := range src {
			src[c] = channelSource{comp: c, column: -1}
		}
		return src, nil, nil
	}
	switch {
	case len(h.Palette) > 1 || len(h.ComponentMap) > 1:
		return nil, nil, fmt.Errorf("jpeg2000: the JP2 header holds %d palette boxes (pclr) and %d component "+
			"mapping boxes (cmap); T.800 I.5.3.4 and I.5.3.5 allow one of each", len(h.Palette), len(h.ComponentMap))
	case len(h.ComponentMap) == 0:
		return nil, nil, fmt.Errorf("jpeg2000: the JP2 header holds a palette box (pclr) and no component " +
			"mapping box (cmap) to say which component indexes it; T.800 I.5.3.4 requires both")
	case len(h.Palette) == 0:
		return nil, nil, fmt.Errorf("jpeg2000: the JP2 header holds a component mapping box (cmap) and no " +
			"palette box (pclr); T.800 I.5.3.5 allows one only with the other")
	}
	pal, err := box.ParsePalette(h.Palette[0])
	if err != nil {
		return nil, nil, err
	}
	cmap, err := box.ParseComponentMap(h.ComponentMap[0])
	if err != nil {
		return nil, nil, err
	}
	src := make([]channelSource, len(cmap))
	for i, m := range cmap {
		c := int(m.Component)
		if c >= numComp {
			return nil, nil, fmt.Errorf("jpeg2000: channel %d of the component mapping box (cmap) comes from "+
				"component %d, and the codestream has %d", i, c, numComp)
		}
		switch {
		case m.Type == 0 && m.Column == 0:
			src[i] = channelSource{comp: c, column: -1}
		case m.Type == 1 && int(m.Column) < len(pal.Depth):
			src[i] = channelSource{comp: c, column: int(m.Column)}
		default:
			return nil, nil, fmt.Errorf("jpeg2000: channel %d of the component mapping box (cmap) has mapping "+
				"type %d and palette column %d; T.800 Table I.14 has type 0 with column 0, and type 1 with "+
				"one of the palette's %d columns", i, m.Type, m.Column, len(pal.Depth))
		}
	}
	return src, pal, nil
}

// definedChannels returns, for n channels, the order the image holds them
// in, how many of them are colors, and the type of the opacity channel, from
// the channel definition box. With no box the order is the stored one, and a
// fourth channel of a colorspace of three colors is the opacity it has always
// been read as.
func (d *decoder) definedChannels(n int) (order []int, colors int, opacity uint16, err error) {
	h := d.jp2Header
	if h == nil || len(h.ChannelDef) == 0 {
		order = make([]int, n)
		for i := range order {
			order[i] = i
		}
		colors = n
		if n == 4 && d.boxColors() != 4 {
			colors = 3
		}
		return order, colors, 0, nil
	}
	if len(h.ChannelDef) > 1 {
		return nil, 0, 0, fmt.Errorf("jpeg2000: the JP2 header holds %d channel definition boxes (cdef); "+
			"T.800 I.5.3.6 allows one", len(h.ChannelDef))
	}
	defs, err := box.ParseChannelDef(h.ChannelDef[0])
	if err != nil {
		return nil, 0, 0, err
	}
	seen := make([]bool, n)
	byColor := make([]int, n+1) // the channel of each color, by association
	for i := range byColor {
		byColor[i] = -1
	}
	alpha := -1
	for _, df := range defs {
		ch := int(df.Channel)
		if ch >= n {
			return nil, 0, 0, fmt.Errorf("jpeg2000: the channel definition box (cdef) describes channel %d, "+
				"and there are %d", ch, n)
		}
		if seen[ch] {
			return nil, 0, 0, fmt.Errorf("jpeg2000: the channel definition box (cdef) describes channel %d twice", ch)
		}
		seen[ch] = true
		switch df.Type {
		case box.ChannelColor:
			a := int(df.Assoc)
			if a == box.AssocWholeImage || a > n {
				return nil, 0, 0, fmt.Errorf("jpeg2000: the channel definition box (cdef) associates color "+
					"channel %d with %d, which is no color of %d channels", ch, a, n)
			}
			if byColor[a] >= 0 {
				if d.ftyp.SharesColors() {
					return nil, 0, 0, unsupportedf("several channels of one color, such as those of a Bayer "+
						"pattern, as an image.Image (the channel definition box gives color %d to channels %d and "+
						"%d; DecodeFloat returns the components as stored)", a, byColor[a], ch)
				}
				return nil, 0, 0, fmt.Errorf("jpeg2000: the channel definition box (cdef) gives color %d to "+
					"channels %d and %d", a, byColor[a], ch)
			}
			byColor[a] = ch
			colors++
		case box.ChannelOpacity, box.ChannelPremultiplied:
			if df.Assoc != box.AssocWholeImage {
				return nil, 0, 0, unsupportedf("an opacity channel that applies to one color "+
					"(channel %d, association %d in the channel definition box)", ch, df.Assoc)
			}
			if alpha >= 0 {
				return nil, 0, 0, unsupportedf("more than one opacity channel (channels %d and %d in the "+
					"channel definition box)", alpha, ch)
			}
			alpha, opacity = ch, df.Type
		case box.ChannelUnspecified:
			return nil, 0, 0, unsupportedf("a channel of unspecified type as an image.Image "+
				"(channel %d in the channel definition box)", ch)
		default:
			if df.Type == box.ChannelApplication && d.ftyp.HasApplicationColor() {
				return nil, 0, 0, unsupportedf("a channel whose color the application defines, as an image.Image "+
					"(the channel definition box gives channel %d type 3; DecodeFloat returns the components as "+
					"stored)", ch)
			}
			return nil, 0, 0, fmt.Errorf("jpeg2000: the channel definition box (cdef) gives channel %d type %d, "+
				"which T.800 Table I.16 reserves", ch, df.Type)
		}
	}
	for ch, ok := range seen {
		if !ok {
			return nil, 0, 0, fmt.Errorf("jpeg2000: the channel definition box (cdef) does not describe "+
				"channel %d; T.800 I.5.3.6 requires it to describe all %d", ch, n)
		}
	}
	if want := d.boxColors(); want != 0 && colors != want {
		return nil, 0, 0, fmt.Errorf("jpeg2000: the channel definition box (cdef) defines %d colors, and the "+
			"colorspace the color specification box names (EnumCS %d) has %d",
			colors, d.jp2Header.ColorSpec.EnumeratedColorspace, want)
	}
	for a := 1; a <= colors; a++ {
		if byColor[a] < 0 {
			return nil, 0, 0, fmt.Errorf("jpeg2000: the channel definition box (cdef) gives no channel color %d "+
				"of %d", a, colors)
		}
		order = append(order, byColor[a])
	}
	if alpha >= 0 {
		order = append(order, alpha)
	}
	return order, colors, opacity, nil
}

// boxColors is the number of colors of the colorspace the color
// specification box names by number, and 0 where it gives a profile, names a
// number this package does not know, or there is no box; getColorSpace says
// which.
func (d *decoder) boxColors() int {
	switch d.getColorSpace() {
	case ColorSpaceUnknown, ColorSpaceUnspecified:
		return 0
	case ColorSpaceGray, ColorSpaceBilevel:
		return 1
	case ColorSpaceCMYK:
		return 4
	}
	return 3
}

// checkDepths sets the plan's precision, which every channel has to share,
// and refuses a palette whose values an image.Image cannot hold.
func (p *channelPlan) checkDepths(d *decoder) error {
	for i, s := range p.sources {
		ci := d.header.ComponentInfo[s.comp]
		prec := ci.Precision()
		if s.column >= 0 {
			if p.palette.Signed[s.column] {
				return unsupportedf("a palette column of signed values as an image.Image (column %d)", s.column)
			}
			prec = p.palette.Depth[s.column]
			if prec > 31 {
				return unsupportedf("a palette column of %d bits as an image.Image (column %d)", prec, s.column)
			}
		}
		if i == 0 {
			p.precision = prec
			continue
		}
		if prec != p.precision {
			return unsupportedf("returning channels of different precisions as an image.Image "+
				"(channel %d has %d bits, channel 0 has %d)", i, prec, p.precision)
		}
	}
	return nil
}

// checkShape refuses colors and an opacity that no image type of the
// standard library holds as the file says: CMYK other than four channels of
// eight bits, and any count of colors but one and three elsewhere. A file
// with no channel definition box is held only to the count of its channels,
// as it always has been, and the count is not this: it is asked after the
// dimensions (checkCount), which refuse a header that costs too much first.
func (p *channelPlan) checkShape(colors int, defined bool) error {
	n := len(p.sources)
	if p.cmyk {
		if n != 4 || colors != 4 {
			return unsupportedf("CMYK with %d channels as an image.Image (image.CMYK holds the four colors "+
				"and nothing else)", n)
		}
		if p.precision != 8 {
			return unsupportedf("CMYK of %d bits as an image.Image (image.CMYK holds 8)", p.precision)
		}
		return nil
	}
	if !defined || colors == 3 || colors == 1 && n == 1 {
		return nil
	}
	if colors == 1 {
		return unsupportedf("a gray image with an opacity channel as an image.Image")
	}
	return unsupportedf("%d color channels as an image.Image", colors)
}

// channels returns the image's channels from the decoded components, in the
// order the image holds them. A component is used in place where it can be:
// a second channel from the same component is a copy, so that converting
// the colorspace of one does not convert the other.
func (p *channelPlan) channels(componentData [][]int32) ([][]int32, error) {
	out := make([][]int32, len(p.sources))
	used := make(map[int]bool, len(p.sources))
	for i, s := range p.sources {
		src := componentData[s.comp]
		if s.column < 0 {
			if used[s.comp] {
				src = append([]int32(nil), src...)
			}
			used[s.comp] = true
			out[i] = src
			continue
		}
		col := p.palette.Entries[s.column]
		plane := make([]int32, len(src))
		for j, v := range src {
			if v < 0 || int64(v) >= int64(len(col)) {
				return nil, fmt.Errorf("jpeg2000: component %d holds the palette index %d, and the palette box "+
					"(pclr) has %d entries", s.comp, v, len(col))
			}
			plane[j] = int32(col[v])
		}
		out[i] = plane
	}
	return out, nil
}

// channelImage builds the image from the decoded components: the channels in
// the image's order, the colorspace converted (as OpenJPEG converts it where
// matchOpenJPEG says so, Config.MatchOpenJPEG), and the type the file calls
// for.
func (d *decoder) channelImage(p *channelPlan, componentData [][]int32, width, height, precision int, matchOpenJPEG bool) (image.Image, error) {
	planes, err := p.channels(componentData)
	if err != nil {
		return nil, err
	}
	if p.palette != nil {
		precision = p.precision
	}
	if p.cmyk {
		return cmykImage(planes, width, height), nil
	}
	if conv := d.colorConversion(matchOpenJPEG); conv != nil {
		conv(planes, precision)
	}
	img, err := d.createImage(planes, width, height, len(planes), precision)
	if err != nil || p.opacity != box.ChannelOpacity {
		return img, err
	}
	// createImage stores each channel as it is, so its pixels already hold
	// the straight values; only the type that says so is different.
	switch m := img.(type) {
	case *image.RGBA:
		return &image.NRGBA{Pix: m.Pix, Stride: m.Stride, Rect: m.Rect}, nil
	case *image.RGBA64:
		return &image.NRGBA64{Pix: m.Pix, Stride: m.Stride, Rect: m.Rect}, nil
	}
	return nil, unsupportedf("a straight opacity channel in a %T", img)
}

// cmykImage returns four 8-bit channels as an image.CMYK, each sample as it
// is stored. The file's samples and image.CMYK's mean the same thing: 0 is no
// ink, which is what OpenJPEG's color_cmyk_to_rgb takes them for when it
// inverts each before multiplying. A sample past the range, which only a
// lossy decode makes, is clamped to it.
func cmykImage(planes [][]int32, width, height int) *image.CMYK {
	img := image.NewCMYK(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		row := img.Pix[y*img.Stride:]
		for x := 0; x < width; x++ {
			i := y*width + x
			for c := 0; c < 4; c++ {
				row[4*x+c] = uint8(clampInt32(planes[c][i], 0, 255))
			}
		}
	}
	return img
}
