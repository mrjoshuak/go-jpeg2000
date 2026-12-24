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

	"github.com/mrjoshuak/go-jpeg2000/internal/box"
)

// channelSource is where one channel of the image comes from: a component of
// the codestream.
type channelSource struct {
	comp int
}

// channelPlan is what a decode to an image.Image builds from the codestream's
// components. It is made before anything is decoded, so that what cannot be
// returned is refused before the work.
type channelPlan struct {
	// sources is the image's channels in the order the image holds them:
	// the colors in the order of the colorspace, then the opacity if any.
	sources []channelSource
	// opacity is the channel definition's type for the opacity channel,
	// box.ChannelOpacity or box.ChannelPremultiplied, and 0 when the box
	// names none. A fourth channel of a file with no channel definition box
	// is returned as premultiplied, as it always has been, and is 0 here.
	opacity uint16
}

// planChannels reads the channel definition box against a codestream of
// numComp components whose planes are width by height, and refuses what
// cannot be returned as an image.Image.
func (d *decoder) planChannels(numComp, width, height int) (*channelPlan, error) {
	order, colors, opacity, err := d.definedChannels(numComp)
	if err != nil {
		return nil, err
	}
	p := &channelPlan{opacity: opacity}
	for _, ch := range order {
		p.sources = append(p.sources, channelSource{comp: ch})
	}
	if err := p.checkShape(colors, d.jp2Header != nil && len(d.jp2Header.ChannelDef) > 0); err != nil {
		return nil, err
	}
	return p, nil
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
// number this package does not know, or there is no box.
func (d *decoder) boxColors() int {
	h := d.jp2Header
	if h == nil || h.ColorSpec == nil || h.ColorSpec.Method != 1 {
		return 0
	}
	switch d.getColorSpace() {
	case ColorSpaceUnknown, ColorSpaceUnspecified:
		return 0
	case ColorSpaceGray, ColorSpaceBilevel:
		return 1
	case ColorSpaceCMYK, ColorSpaceYCCK:
		return 4
	}
	return 3
}

// checkShape refuses colors and an opacity that no image type of the
// standard library holds as the file says: any count of colors but one and
// three. A file
// with no channel definition box is held only to the count of its channels,
// as it always has been.
func (p *channelPlan) checkShape(colors int, defined bool) error {
	n := len(p.sources)
	if !defined || colors == 3 || colors == 1 && n == 1 {
		return imageComponentCount(n)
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
		if used[s.comp] {
			src = append([]int32(nil), src...)
		}
		used[s.comp] = true
		out[i] = src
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
	if conv := colorConversionFor(d.getColorSpace(), matchOpenJPEG); conv != nil {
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
