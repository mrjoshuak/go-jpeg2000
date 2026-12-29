package jpeg2000

import (
	"bytes"
	"errors"
	"fmt"
	"sort"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
	"github.com/mrjoshuak/go-jpeg2000/internal/entropy"
	"github.com/mrjoshuak/go-jpeg2000/internal/tcd"
)

// DecoderOption configures a ProgressiveDecoder. There are no options.
type DecoderOption func(*ProgressiveDecoder)

// ProgressiveDecoder accepts wavelet packets incrementally and produces
// a continuously improving FloatImage. Packets can arrive in any order;
// each call to Reconstruct produces the best image possible from the
// packets received so far.
//
// Each precinct is decoded on its own: a conforming packet header names the
// code-blocks that contribute, the coding passes each contributes and the
// bytes those occupy, so a precinct's packets carry everything needed to place
// its coefficients. Where the codestream has several quality layers, a
// precinct's packets are used in layer order from the first and as far as
// they have arrived without a gap, because each continues the one before.
// The image is as large as the highest resolution anything has arrived of, with
// something of each one below it; what is missing of a resolution is made from
// the ones below.
//
// A reconstruction sets up every resolution of every component of each tile
// that has a packet, and is refused when those pass 2^19, which is 29,000
// tiles of three components in six resolutions. The decode entry points hold
// only an incomplete codestream to that number; this decoder is fed packets,
// cannot tell whether a codestream was complete, and applies it to all.
//
// It reconstructs integer samples. A codestream carrying an NLT point
// transform comes back as the integers that transform maps from, not as the
// floating-point values DecodeFloat returns. Until every packet has been fed
// those are integers of finite values, as in DecodeFloat. A sample
// reconstructed outside its component's range is returned as the nearest value
// in it, as DecodeFloat returns it.
//
// What it refuses with an error wrapping ErrUnsupportedFeature is what
// DecodeFloat refuses with one, except for this. It reads one thing DecodeFloat
// refuses: an NLT of type 3 over signed samples of up to 24 bits that are not of
// 16, which DecodeFloat has no floating-point type for and this returns as the
// integers they are. And it refuses four things DecodeFloat reads:
//
//   - subsampled components
//   - coefficients wider than 32 bits, as lossless binary32 samples have
//   - packets a PacketAddress cannot tell apart: those of more than 256
//     components, or of more than 65,536 precincts of one resolution
//   - samples deeper than 24 bits under an NLT; without one, both refuse them,
//     since float32 does not hold them exactly
//
// Decode is not the measure. It refuses what no image.Image holds, such as
// signed samples or two components, and this returns those.
type ProgressiveDecoder struct {
	header       *codestream.Header
	receivedPkts map[PacketAddress][]byte

	// described is every packet the headers describe, none of them in a
	// codestream. FeedPacket keeps an address only if it is one of them, so all
	// have arrived when as many are held.
	described *PacketIndex
	complete  bool

	// sampleLimit bounds the samples Reconstruct will allocate. When the
	// decoder was built from a codestream it is derived from that
	// codestream's length, so a corrupt SIZ cannot outgrow its input.
	sampleLimit int

	// tileHeaders holds the header in force for each tile whose tile-part
	// headers replace part of the main header. Only a decoder built from a
	// codestream has it: a main header alone does not say what the tile-part
	// headers hold.
	tileHeaders map[int]*codestream.Header
}

// NewProgressiveDecoderFromCodestream creates a progressive decoder from a raw
// J2K codestream. It parses the main header and initializes the decoder.
//
// It returns an error wrapping ErrUnsupportedFeature for a codestream that uses
// something this decoder does not implement, in the main header or in any
// tile-part header, and an error for one with a tile-part whose header,
// length or tile number is wrong, unless SetDefaultTolerance has made the default Tolerant.
func NewProgressiveDecoderFromCodestream(cs []byte) (*ProgressiveDecoder, error) {
	header, err := parseMainHeader(cs)
	if err != nil {
		return nil, fmt.Errorf("parsing codestream header: %w", err)
	}
	// The tile-part headers, which may refuse the codestream on their own or
	// replace the quantization or region of interest of single tiles.
	d := &decoder{codestream: cs, header: header}
	if err := d.checkSupported(); err != nil {
		return nil, err
	}
	// One that ends early is a prefix, whose packets are still to come.
	if len(d.malformed) > 0 && !tolerant(nil) {
		return nil, d.malformed[0]
	}
	pd, err := NewProgressiveDecoder(header)
	if err != nil {
		return nil, err
	}
	pd.sampleLimit = maxDecodedSamples
	pd.tileHeaders = d.tileHeaders
	if pd.described, err = describedBy(pd.header, pd.tileHeaders); err != nil {
		return nil, err
	}
	return pd, nil
}

// NewProgressiveDecoder creates a progressive decoder from a parsed
// codestream header, which must contain SIZ, COD, and QCD markers. The header's
// type is of a package internal to this module, so only this module can call
// it: elsewhere, use NewProgressiveDecoderFromCodestream.
//
// It returns an error wrapping ErrUnsupportedFeature for a main header that
// uses something this decoder does not implement. It is given the main header
// only, so it cannot see what a tile-part header changes for one tile; build
// the decoder with NewProgressiveDecoderFromCodestream for that.
func NewProgressiveDecoder(header *codestream.Header, opts ...DecoderOption) (*ProgressiveDecoder, error) {
	if header == nil {
		return nil, fmt.Errorf("header is nil")
	}
	if err := header.Validate(); err != nil {
		if refusal := extensionError(err); refusal != nil {
			return nil, refusal
		}
		return nil, fmt.Errorf("invalid header: %w", err)
	}
	header, err := imageHeader(header, scopeSamples)
	if err != nil {
		return nil, err
	}
	if err := checkProgressive(header); err != nil {
		return nil, err
	}

	if err := componentAddressRefusal(header); err != nil {
		return nil, err
	}
	if n := uint64(header.NumTilesX) * uint64(header.NumTilesY); n > codestream.MaxTiles {
		return nil, fmt.Errorf("jpeg2000: tile grid %dx%d is outside the 1..%d tile range",
			header.NumTilesX, header.NumTilesY, codestream.MaxTiles)
	}
	if err := gridAddressRefusal(header); err != nil {
		return nil, err
	}

	described, err := describedBy(header, nil)
	if err != nil {
		return nil, err
	}
	pd := &ProgressiveDecoder{
		header:       header,
		described:    described,
		receivedPkts: make(map[PacketAddress][]byte),
		sampleLimit:  tcd.DefaultSampleLimit,
	}

	for _, opt := range opts {
		opt(pd)
	}

	return pd, nil
}

// gridAddressRefusal is precinctAddressRefusal for every tile of a header
// whose components are not subsampled (checkProgressive). How many precincts a
// tile has across depends on its column, and how many down on its row, so the
// tile with the most is where the widest column crosses the tallest row.
func gridAddressRefusal(h *codestream.Header) error {
	nx, ny := int(h.NumTilesX), int(h.NumTilesY)
	for r := 0; r < h.CodingStyle.NumResolutions(); r++ {
		ppx, ppy := precinctExps(h.CodingStyle, r)
		most := func(n int, of func(t int) int) (at, count int) {
			for t := 0; t < n; t++ {
				if c := of(t); c > count {
					at, count = t, c
				}
			}
			return at, count
		}
		across, _ := most(nx, func(t int) int {
			x0, _, x1, _ := h.TileBounds(t, 0)
			w, _ := precinctGridDims(x0, x0, x1, x1, h.CodingStyle.NumResolutions(), r, ppx, ppy)
			return w
		})
		down, _ := most(ny, func(t int) int {
			_, y0, _, y1 := h.TileBounds(0, t)
			_, n := precinctGridDims(y0, y0, y1, y1, h.CodingStyle.NumResolutions(), r, ppx, ppy)
			return n
		})
		tx0, ty0, tx1, ty1 := h.TileBounds(across, down)
		if err := precinctAddressRefusal(h, down*nx+across, tx0, ty0, tx1, ty1); err != nil {
			return err
		}
	}
	return nil
}

// checkProgressive refuses the two layouts Reconstruct does not implement and
// the full decoder does.
//
// Reconstruct copies each tile-component into its plane sample for sample, so
// a subsampled component fills a corner of its plane and leaves the rest
// zero. And it decodes into 32-bit coefficients only: a codestream whose
// coefficients need 64-bit words, which is what binary32 samples produce, has
// its inverse wavelet run over the empty 64-bit plane while the 32-bit one is
// returned untransformed. A constant binary32 image came back as its LL band in
// one corner and zeros everywhere else, with no error. Beside the two layouts
// it refuses samples deeper than float32 holds, as DecodeFloat does.
func checkProgressive(h *codestream.Header) error {
	for c, ci := range h.ComponentInfo {
		if ci.SubsamplingX != 1 || ci.SubsamplingY != 1 {
			return unsupportedf("subsampled components in the progressive decoder "+
				"(component %d is subsampled %dx%d)", c, ci.SubsamplingX, ci.SubsamplingY)
		}
	}
	if h.WideSamples() {
		return unsupportedf("coefficients wider than 32 bits in the progressive decoder " +
			"(a magnitude budget above 31 bit-planes, as binary32 samples need)")
	}
	// Reconstruct returns integers as float32 and applies no NLT, so every
	// component deeper than float32 holds is refused, NLT or not.
	return checkFloat32Depth(h, false)
}

// FeedPacket accepts a single packet. Packets can arrive in any order. An
// address the codestream's headers give no packet is an error, and the packet
// is not kept.
//
// A packet has to be fed whole. One that is short is accepted here, because a
// packet can only be read after those of the layers before it, which may not
// have arrived; Reconstruct is what refuses it.
//
// A packet fed again replaces the one held for its address, so feeding a
// short one again whole puts it right. The exception is data that the packet
// held begins with: that is the same packet with less of it, and what is held
// stays. A packet with no Data, which ExtractPackets has for one its
// codestream does not hold, is one that has not arrived, and is not kept.
func (d *ProgressiveDecoder) FeedPacket(p Packet) error {
	if !d.described.describes(p.Address) {
		a := p.Address
		return fmt.Errorf("jpeg2000: the codestream has no packet of tile %d, resolution %d, layer %d, component %d, precinct %d",
			a.Tile, a.Resolution, a.Layer, a.Component, a.Precinct)
	}
	if bytes.HasPrefix(d.receivedPkts[p.Address], p.Data) {
		return nil
	}
	data := make([]byte, len(p.Data))
	copy(data, p.Data)
	d.receivedPkts[p.Address] = data
	d.complete = len(d.receivedPkts) == d.described.Len()
	return nil
}

// ReceivedPackets returns the addresses of the packets held, by tile,
// resolution, layer, component and precinct.
func (d *ProgressiveDecoder) ReceivedPackets() []PacketAddress {
	goneThrough(len(d.receivedPkts))
	addrs := make([]PacketAddress, 0, len(d.receivedPkts))
	for addr := range d.receivedPkts {
		addrs = append(addrs, addr)
	}
	sort.Slice(addrs, func(i, j int) bool {
		a, b := addrs[i], addrs[j]
		if a.Tile != b.Tile {
			return a.Tile < b.Tile
		}
		if a.Resolution != b.Resolution {
			return a.Resolution < b.Resolution
		}
		if a.Layer != b.Layer {
			return a.Layer < b.Layer
		}
		if a.Component != b.Component {
			return a.Component < b.Component
		}
		return a.Precinct < b.Precinct
	})
	return addrs
}

// countGoneThrough, where a test sets it, is told of the packets received
// that a reconstruction goes through, each time it goes through them.
var countGoneThrough func(packets int)

func goneThrough(packets int) {
	if countGoneThrough != nil {
		countGoneThrough(packets)
	}
}

// ofTile returns the addresses at the front of addrs that are of one tile, and
// the rest. addrs is in the order of ReceivedPackets, by tile first, and holds
// none of a tile before this one.
func ofTile(addrs []PacketAddress, tile int) (these, rest []PacketAddress) {
	n := 0
	for n < len(addrs) && int(addrs[n].Tile) == tile {
		n++
	}
	goneThrough(n)
	return addrs[:n], addrs[n:]
}

// Complete reports whether every packet the codestream's headers describe has
// been received: one for each layer of each precinct of each resolution of each
// tile-component that has samples there. It does not say that each is whole,
// which Reconstruct finds.
func (d *ProgressiveDecoder) Complete() bool {
	return d.complete
}

// Reconstruct produces the best image possible from packets received so far.
// If no packets have been received, it returns a zero-valued FloatImage, of the
// size DecodeFloatConfig returns at the most Config.ReduceResolution the file
// allows.
//
// The reconstruction follows the same pipeline as the standard decoder:
// initialize tile structures, apply inverse DWT, inverse MCT, and DC level
// shift. Resolution reduction is determined by which packets have been received.
//
// A packet that ends before what its header says it holds is refused: there is
// no image, and an error that wraps ErrTruncated and names the packet. Feeding
// the whole packet clears it. A short packet is found once every layer before
// it in its precinct has arrived; until then it takes no part in the image.
// Neither depends on the order the packets were fed in. A packet that has more
// bytes than its header says is refused too, as a decode refuses the file it is
// from: its length came from a PLT marker segment, and the two contradict each
// other.
//
// The decoder takes no Config, so SetDefaultTolerance(Tolerant), which is for
// the whole program, is the way to have an image all the same: the one the
// packets give without the short packet and the later layers of its precinct,
// which cannot be read without it. A packet longer than its header says is then
// read by its header. Nothing reports that there was either.
//
// It is not the way to one where an HT code-block is damaged, or has
// coefficients of more bit-planes than are held here. A tolerant decode leaves
// such a block at zero and lists it in its Report. There is no report here, so
// Reconstruct refuses the block whatever the default, with an error of the kind
// a strict decode returns.
func (d *ProgressiveDecoder) Reconstruct() (*FloatImage, error) {
	h := d.header
	numComp := int(h.NumComponents)

	if numComp == 0 || len(h.ComponentInfo) == 0 {
		return nil, fmt.Errorf("invalid image: no components")
	}

	if h.ImageXOffset >= h.ImageWidth || h.ImageYOffset >= h.ImageHeight {
		return nil, fmt.Errorf("jpeg2000: SIZ image offset %dx%d is outside image %dx%d",
			h.ImageXOffset, h.ImageYOffset, h.ImageWidth, h.ImageHeight)
	}

	if err := d.checkResolutions(); err != nil {
		return nil, err
	}
	readable, err := d.withoutShortPackets()
	if err != nil {
		return nil, err
	}
	d = readable
	// With no packet of it, an image whose offset empties its lowest resolutions
	// is at the lowest that has a sample. Packets are of resolutions with samples,
	// so any of them puts it there or higher.
	reduce := min(d.bestReduction(), mostReduction(h, fewestLevels(h)))

	width := reducedExtent(int(h.ImageXOffset), int(h.ImageWidth), reduce)
	height := reducedExtent(int(h.ImageYOffset), int(h.ImageHeight), reduce)
	limit := d.sampleLimit
	if limit <= 0 {
		limit = tcd.DefaultSampleLimit
	}
	if height > limit/width || numComp > limit/(width*height) {
		return nil, fmt.Errorf("jpeg2000: %d component planes of %dx%d exceed the %d sample limit",
			numComp, width, height, limit)
	}

	precision := h.ComponentInfo[0].Precision()
	signed := h.ComponentInfo[0].IsSigned()

	componentData := make([][]int32, numComp)
	for c := 0; c < numComp; c++ {
		componentData[c] = make([]int32, width*height)
	}

	if len(d.receivedPkts) == 0 {
		return d.buildFloatImage(componentData, width, height, numComp, precision, signed)
	}

	numTiles := int(uint64(h.NumTilesX) * uint64(h.NumTilesY))
	if h.NumTilesX == 0 || h.NumTilesY == 0 || uint64(h.NumTilesX)*uint64(h.NumTilesY) > codestream.MaxTiles {
		return nil, fmt.Errorf("jpeg2000: tile grid %dx%d is outside the 1..%d tile range",
			h.NumTilesX, h.NumTilesY, codestream.MaxTiles)
	}
	mainTileDec := tcd.NewTileDecoder(h)
	mainTileDec.SetReduceResolution(reduce)
	mainTileDec.SetSampleLimit(limit)
	// Under the irreversible color transform the first three components stay
	// in floating point until it has been undone; see ictDecode.
	ict := newICTDecode(h, numComp, width*height)
	rct := &rctDecode{}
	partial := !d.complete
	hasData := d.tilesWithData()
	addrs := d.ReceivedPackets()
	sampled := newSampledComponents(h)

	for tileIdx := 0; tileIdx < numTiles; tileIdx++ {
		if !hasData[uint16(tileIdx)] {
			continue
		}
		var received []PacketAddress
		received, addrs = ofTile(addrs, tileIdx)

		// A tile whose tile-part headers replace part of the main header is
		// decoded from its own.
		h, tileDec := h, mainTileDec
		if th := d.tileHeaders[tileIdx]; th != nil {
			h = th
			tileDec = tcd.NewTileDecoder(th)
			tileDec.SetReduceResolution(reduce)
			tileDec.SetSampleLimit(limit)
		}

		comps := sampled.in(h.TileBounds(tileIdx%int(h.NumTilesX), tileIdx/int(h.NumTilesX)))
		if err := tileDec.InitTileOf(tileIdx, comps); err != nil {
			return nil, fmt.Errorf("jpeg2000: tile %d: %w", tileIdx, err)
		}
		tile := tileDec.Tile()
		if tile == nil {
			continue
		}

		// Decode received packets into tile component data.
		//
		// The packets of one precinct, one per quality layer, are a single
		// description that each layer continues: a code-block's inclusion,
		// its length field width and its coding passes all carry over from
		// the layers before. So they are decoded together and in layer order,
		// as far as they run without a gap from the first; a layer that has
		// arrived ahead of one before it cannot be read yet.
		numRes := int(h.CodingStyle.NumDecompositions) + 1
		bestRes := numRes - 1 - reduce
		type precinctKey struct{ comp, res, prec int }
		seen := map[precinctKey]bool{}
		// The partition of each component and resolution of this tile that
		// has a packet, worked out once and the first time one of its
		// precincts is decoded. A precinct is built when a packet of its own
		// that is not empty is read. Each used to be decoded in a table of
		// the whole resolution built for it alone, which is the square of
		// the work: a valid 128x128 image under the smallest precincts, 5,632
		// packets, took 21 seconds to reconstruct where a whole decode takes
		// a hundredth of one.
		tables := map[[2]int]*precinctSet{}
		for _, addr := range received {
			if int(addr.Resolution) > bestRes {
				continue
			}
			comp := int(addr.Component)
			res := int(addr.Resolution)
			key := precinctKey{comp, res, int(addr.Precinct)}
			if seen[key] {
				continue
			}
			seen[key] = true
			var layers [][]byte
			for l := 0; l < h.CodingStyle.Layers(); l++ {
				a := addr
				a.Layer = uint16(l)
				pktData, ok := d.receivedPkts[a]
				if !ok {
					break
				}
				layers = append(layers, pktData)
			}
			if tc := tile.Component(comp); tc != nil {
				set, built := tables[[2]int{comp, res}]
				if !built {
					set = precinctSetOf(h, tc, res)
					tables[[2]int{comp, res}] = set
				}
				if err := decodePacketsIntoTile(h, tc, comp, res, int(addr.Precinct), layers, set); err != nil {
					return nil, fmt.Errorf("jpeg2000: tile %d: %w", tileIdx, err)
				}
			}
		}

		imgXOff := codestream.CeilShift(int(h.ImageXOffset), reduce)
		imgYOff := codestream.CeilShift(int(h.ImageYOffset), reduce)

		for _, tc := range tile.Components {
			c := tc.Index
			if c >= numComp {
				continue
			}

			tileDec.ApplyInverseDWT(tc)
			partial = partial || tc.Truncated != nil

			at := placement{dx: 1, dy: 1, xOff: imgXOff, yOff: imgYOff, width: width, height: height}
			placeSamples(componentData[c], tc.Data, tc, at)
			ict.place(c, tc, at)
			rct.place(c, tc, at, componentData)
		}
	}

	// Apply inverse MCT
	if h.CodingStyle.MultipleComponentXf != 0 && numComp >= 3 {
		if h.CodingStyle.IsReversible() {
			rct.finish(componentData)
		} else if ict != nil {
			ict.finish(componentData)
		}
	}

	levelShift(h, componentData)
	holdFloatWords(h, componentData, approximate(h, reduce, partial))

	return d.buildFloatImage(componentData, width, height, numComp, precision, signed)
}

// withoutShortPackets reads the header of every packet that can be read and
// returns the decoder the ones that are whole make: d itself when none is
// short. By default a short one is an error, and so is one whose header has a
// value no codestream holds. Under a tolerant default it is
// left out, with the later layers of its precinct, before anything is worked
// out from which packets there are, the size of the image included. One with an
// undeclared marker shows the file to be malformed and is an error under both.
//
// The packets' bytes are not kept here, and each precinct is let go before the
// next is read.
func (d *ProgressiveDecoder) withoutShortPackets() (*ProgressiveDecoder, error) {
	type precinctKey struct {
		tile      uint16
		res, comp uint8
		prec      uint16
	}
	keyOf := func(a PacketAddress) precinctKey {
		return precinctKey{a.Tile, a.Resolution, a.Component, a.Precinct}
	}
	seen := map[precinctKey]bool{}
	short := map[precinctKey]uint16{} // the layer of the short packet
	for _, addr := range d.ReceivedPackets() {
		key := keyOf(addr)
		if seen[key] {
			continue
		}
		seen[key] = true
		at, err := d.unusableLayer(addr)
		if err == nil {
			continue
		}
		if err != errPacketShort && (!tolerant(nil) || !isPacketValue(err)) {
			return nil, fmt.Errorf("jpeg2000: the packet of tile %d, resolution %d, layer %d, component %d, precinct %d "+
				"cannot be read: %w", at.Tile, at.Resolution, at.Layer, at.Component, at.Precinct, err)
		}
		if !tolerant(nil) {
			return nil, fmt.Errorf("jpeg2000: the packet of tile %d, resolution %d, layer %d, component %d, precinct %d "+
				"is not whole: its header says it holds more than the %d bytes fed; feed the whole packet to replace it: %w",
				at.Tile, at.Resolution, at.Layer, at.Component, at.Precinct, len(d.receivedPkts[at]), ErrTruncated)
		}
		short[key] = at.Layer
	}
	if len(short) == 0 {
		return d, nil
	}
	whole := *d
	whole.complete = false
	whole.receivedPkts = make(map[PacketAddress][]byte, len(d.receivedPkts))
	for addr, data := range d.receivedPkts {
		if from, isShort := short[keyOf(addr)]; isShort && addr.Layer >= from {
			continue
		}
		whole.receivedPkts[addr] = data
	}
	return &whole, nil
}

// headerOf returns the header in force for a tile.
func (d *ProgressiveDecoder) headerOf(tile uint16) *codestream.Header {
	if th := d.tileHeaders[int(tile)]; th != nil {
		return th
	}
	return d.header
}

// errPacketShort is what unusableLayer says of a packet that is not whole.
var errPacketShort = errors.New("the packet is not whole")

// errPacketLong is what it says of one that has more bytes than its header says.
var errPacketLong = fmt.Errorf("its header and the length it was fed with, which PLT gives, contradict each other: %w", ErrTruncated)

// unusableLayer reads the packets of one precinct in layer order from the
// first, as far as they have arrived without a gap, and returns the address of
// the first that cannot be used, and why: it is not whole, its header has a value
// no codestream holds, it has a marker the coding style does not declare, or by
// default it has more bytes than its header says. addr is any packet of the
// precinct.
func (d *ProgressiveDecoder) unusableLayer(addr PacketAddress) (PacketAddress, error) {
	h := d.headerOf(addr.Tile)
	nx := int(h.NumTilesX)
	// No component is subsampled here (checkProgressive), so a tile-component
	// is where its tile is.
	tx0, ty0, tx1, ty1 := h.TileBounds(int(addr.Tile)%nx, int(addr.Tile)/nx)
	set := precinctSetOf(h, &tcd.TileComponent{FullX0: tx0, FullY0: ty0, FullX1: tx1, FullY1: ty1}, int(addr.Resolution))
	// Built by the first packet that is not empty, as in readPacketInto, and by
	// itself: set would keep a table as long as the precinct's number.
	var bands []*bandGeometry
	for l := 0; l < h.CodingStyle.Layers(); l++ {
		addr.Layer = uint16(l)
		data, ok := d.receivedPkts[addr]
		if !ok {
			break
		}
		r := newPktReader(data, h)
		r.placed = true
		var err error
		if readPacketStart(r) {
			if bands == nil {
				bands = set.build(int(addr.Precinct))
			}
			err = readPacketBody(r, bands, l, false)
		} else {
			err = r.undeclared
		}
		if isPacketValue(err) || r.undeclared != nil {
			return addr, err
		}
		if r.overrun || r.short {
			return addr, errPacketShort
		}
		if r.pos != len(data) && !tolerant(nil) {
			return addr, errPacketLong
		}
		if err != nil {
			break // what it is, the decode of the precinct says
		}
	}
	return addr, nil
}

// precinctSetOf works out the precinct partition of one resolution of a tile
// component, for the header in force. It is nil where the resolution has no
// precincts.
func precinctSetOf(h *codestream.Header, tc *tcd.TileComponent, res int) *precinctSet {
	numRes := int(h.CodingStyle.NumDecompositions) + 1
	cbWidth, cbHeight := h.CodingStyle.CodeBlockWidth(), h.CodingStyle.CodeBlockHeight()
	if cbWidth <= 0 || cbHeight <= 0 || res < 0 || res >= numRes {
		return nil
	}
	ppx, ppy := precinctExps(h.CodingStyle, res)
	set := newPrecinctSet(tc.FullX0, tc.FullY0, tc.FullX1, tc.FullY1, numRes, res, cbWidth, cbHeight, ppx, ppy)
	if eagerPrecincts {
		set.buildAll()
	}
	return set
}

// checkResolutions refuses a reconstruction that would set up more
// resolutions of tile-components than maxDecodedResolutions. What is counted
// is what Reconstruct sets up: every resolution of every component of each
// tile that has a packet, by the header (B.5).
//
// The full decoder applies the same budget only to a codestream with fewer
// bytes than its packets, which cannot be complete. This decoder is fed
// packets and does not hold the codestream, so it has no such test to make
// and the budget stands alone.
func (d *ProgressiveDecoder) checkResolutions() error {
	nx, ny := int(d.header.NumTilesX), int(d.header.NumTilesY)
	seen := map[int]bool{}
	sampled := newSampledComponents(d.header)
	var resolutions uint64
	for addr := range d.receivedPkts {
		tile := int(addr.Tile)
		if nx == 0 || tile/nx >= ny || seen[tile] {
			continue
		}
		seen[tile] = true
		h := d.header
		if th := d.tileHeaders[tile]; th != nil {
			h = th
		}
		tx0, ty0, tx1, ty1 := d.header.TileBounds(tile%nx, tile/nx)
		n, _ := tileResolutions(h, sampled.in(tx0, ty0, tx1, ty1), tx0, ty0, tx1, ty1)
		resolutions = addSat(resolutions, n)
	}
	return resolutionRefusal(len(seen), resolutions, 0, -1)
}

// bestReduction returns the number of resolution levels to skip: the image is
// as large as the highest resolution anything has arrived of, with something
// of every one below it.
//
// One precinct is enough. What has not arrived of a resolution is as the ones
// below give it, which is all a smaller image would show, so the larger is
// never the worse of the two. It used to follow the first precinct of each
// resolution alone: a file short of one precinct was twice the size, and 30
// times nearer its source, if that was the sixth than if it was the first,
// and an area away from the top left corner never came to full size.
//
// A resolution of a tile-component that holds no samples has no precinct and
// so no packet (ISO/IEC 15444-1 B.6). One that is so in every tile there is
// anything of is passed: there is nothing of it to arrive.
func (d *ProgressiveDecoder) bestReduction() int {
	h := d.header
	numRes := h.CodingStyle.NumResolutions()
	arrived := make([]bool, numRes)
	for addr := range d.receivedPkts {
		if addr.Layer == 0 {
			arrived[addr.Resolution] = true
		}
	}
	tiles := d.tilesWithData()
	awaited := func(res int) bool {
		for tile := range tiles {
			x0, y0, x1, y1 := h.TileBounds(int(tile)%int(h.NumTilesX), int(tile)/int(h.NumTilesX))
			for c := 0; c < int(h.NumComponents); c++ {
				if precinctCount(h, x0, y0, x1, y1, c, res) > 0 {
					return true
				}
			}
		}
		return false
	}
	best := 0
	for r := 0; r < numRes; r++ {
		if arrived[r] {
			best = r
		} else if awaited(r) {
			break
		}
	}
	return numRes - 1 - best
}

// tilesWithData returns the tiles any packet has arrived of.
func (d *ProgressiveDecoder) tilesWithData() map[uint16]bool {
	tiles := map[uint16]bool{}
	for addr := range d.receivedPkts {
		tiles[addr.Tile] = true
	}
	return tiles
}

// decodePacketsIntoTile decodes the packets of one precinct into tile component
// data. layers holds the precinct's packets in quality-layer order from the
// first, without a gap, and each whole (withoutShortPackets).
//
// A precinct's packets are self-contained as a group: their headers name the
// contributing code-blocks, their zero bit-planes, and the coding passes and
// byte count each layer adds, so the group can be decoded with no reference to
// any other precinct. One packet of the group cannot be decoded apart from the
// layers before it, whose state its header continues. This function used to
// be handed one packet at a time and read each as if it were the first layer,
// which is right only for a codestream with a single layer.
//
// h is the header in force for the precinct's tile. The tile component's
// absolute coordinates are what the subband geometry is derived from, and its
// reduced bounds are those of the array being written into.
//
// set is the resolution's precinct partition, from precinctSetOf. The caller
// works it out once for a resolution and hands it to every precinct of that
// resolution; the precinct itself is built here, by the first of its packets
// that is not empty.
//
// The only error is a precinct that holds something this decoder does not
// implement.
func decodePacketsIntoTile(
	h *codestream.Header,
	tc *tcd.TileComponent,
	comp, res, prec int,
	layers [][]byte,
	set *precinctSet,
) error {
	if len(layers) == 0 {
		return nil
	}
	tileData := tc.Data
	tcWidth, tcHeight := tc.X1-tc.X0, tc.Y1-tc.Y0
	numRes := int(h.CodingStyle.NumDecompositions) + 1
	cbWidth, cbHeight := h.CodingStyle.CodeBlockWidth(), h.CodingStyle.CodeBlockHeight()
	// Every dimension below divides or bounds a loop; a zero would spin
	// forever and a negative would index out of range.
	if tcWidth <= 0 || tcHeight <= 0 || cbWidth <= 0 || cbHeight <= 0 {
		return nil
	}
	if numRes < 1 || res < 0 || res >= numRes || tcWidth*tcHeight > len(tileData) {
		return nil
	}

	if prec < 0 || prec >= set.count() {
		return nil
	}
	ht := h.CodingStyle.UsesHT()
	roiShift := 0
	if comp >= 0 && comp < len(h.ROIShift) {
		roiShift = int(h.ROIShift[comp])
	}
	for layer, pktData := range layers {
		r := newPktReader(pktData, h)
		// The precinct is built by its first packet that is not empty; see
		// readPacketInto.
		if !readPacketStart(r) {
			continue
		}
		if err := readPacketBody(r, set.at(prec), layer, true); err != nil {
			return err
		}
	}

	// A precinct whose packets were all empty was not built, and has no
	// code-block to decode.
	reached := set.reached()
	if prec >= len(reached) {
		return nil
	}
	for b, bg := range reached[prec] {
		sb := bg.sb
		// The code-blocks a packet has included, a row of the band's grid
		// at a time.
		for blocks, i := bg.blocks(), 0; i < len(blocks); {
			cby := blocks[i].at / bg.cbX
			by0 := max(sb.y0, (bg.firstY+cby)*bg.cbH)
			by1 := endWithin((bg.firstY+cby)*bg.cbH, bg.cbH, sb.y1)
			for ; i < len(blocks) && blocks[i].at/bg.cbX == cby; i++ {
				cb, cbx := blocks[i], blocks[i].at%bg.cbX
				if len(cb.data) == 0 {
					continue
				}
				// The code-block width in force is the band's, which B.7
				// clips to the precinct; the declared width placed every
				// block after the first in the wrong columns wherever a
				// precinct was narrower than a code-block.
				bx0 := max(sb.x0, (bg.firstX+cbx)*bg.cbW)
				bx1 := endWithin((bg.firstX+cbx)*bg.cbW, bg.cbW, sb.x1)
				w, hh := bx1-bx0, by1-by0
				if w <= 0 || hh <= 0 {
					continue
				}
				numbps := h.BandMb(comp, res, b) - cb.zeroPlanes
				if roiShift > 0 {
					if err := checkROIBlock(roiShift, comp, numbps, cb.numPasses, ht); err != nil {
						return err
					}
				}
				if ht {
					if err := checkHTPlacement(numbps); err != nil {
						return err
					}
				} else if err := checkMQPlanes(numbps); err != nil {
					return err
				}
				if numbps < 1 {
					continue
				}
				var coeffs []int32
				var truncated []bool
				if ht {
					dec := entropy.GetHTDecoder(w, hh)
					var need int
					var damage error
					coeffs, truncated, need, damage = dec.DecodePlaced(cb.data, numbps, cb.zeroPlanes)
					coeffs = append([]int32(nil), coeffs...)
					entropy.PutHTDecoder(dec)
					if err := checkHTBlock(damage, need, false); err != nil {
						return err
					}
				} else {
					// As far as the packets that have arrived carry the
					// block, and no further.
					t1 := entropy.NewT1(w, hh)
					coeffs, truncated = t1.DecodePasses(cb.data, numbps, cb.numPasses, bg.bandType, h.CodingStyle.CodeBlockStyle)
				}
				for yy := 0; yy < hh; yy++ {
					for xx := 0; xx < w; xx++ {
						dx := sb.ox + bx0 - sb.x0 + xx
						dy := sb.oy + by0 - sb.y0 + yy
						if dx < 0 || dy < 0 || dx >= tcWidth || dy >= tcHeight {
							continue
						}
						tileData[dy*tcWidth+dx] = coeffs[yy*w+xx]
						if truncated != nil && truncated[yy*w+xx] {
							tc.MarkTruncated(dy*tcWidth + dx)
						}
					}
				}
			}
		}
	}
	return nil
}

// buildFloatImage converts int32 component data to a FloatImage.
func (d *ProgressiveDecoder) buildFloatImage(
	componentData [][]int32,
	width, height, numComp, precision int,
	signed bool,
) (*FloatImage, error) {
	components := make([][]float32, numComp)
	for c := 0; c < numComp; c++ {
		components[c] = make([]float32, width*height)
		for i, v := range componentData[c] {
			components[c][i] = float32(v)
		}
	}

	return &FloatImage{
		Width:      width,
		Height:     height,
		Components: components,
		BitDepth:   precision,
		Signed:     signed,
	}, nil
}
