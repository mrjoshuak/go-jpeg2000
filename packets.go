package jpeg2000

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"sort"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// PacketAddress uniquely identifies a packet within a codestream of 256
// components or fewer, no resolution of whose tile-components has more than
// 65,536 precincts. The packets of a codestream with more have no addresses,
// and what returns or takes addresses refuses it (ErrUnsupportedFeature).
type PacketAddress struct {
	Tile       uint16
	Resolution uint8
	Layer      uint16
	Component  uint8
	Precinct   uint16
}

// Packet is a wavelet packet: the atomic unit of progressive data. Data is
// empty for a packet the codestream does not hold whole. A packet it does hold
// is never empty: one that contributes nothing is still a byte or more.
type Packet struct {
	Address PacketAddress
	Data    []byte
}

// packetEntry records a packet's self-contained data.
type packetEntry struct {
	addr PacketAddress
	data []byte
	// offset is where this packet begins in the whole codestream, which is
	// what a ranged read over the network needs; data alone only says how long
	// it is and requires the codestream in hand to locate.
	offset int
}

// PacketRange locates one packet's bytes inside the codestream it came from.
// Offset is from the start of the codestream, so a pair of these is directly a
// HTTP Range header.
type PacketRange struct {
	Offset int
	Length int
}

// PacketIndex maps packet addresses to their self-contained data.
type PacketIndex struct {
	entries []packetEntry
	addrMap map[PacketAddress]int // maps address to entries index

	// header is the codestream's and headers the one in force for each tile
	// it has a tile-part of; a tile of the grid with none is a missing one.
	header  *codestream.Header
	headers map[uint16]*codestream.Header

	// readBytes counts the bytes that were read to build this index,
	// and fromPLT records whether the packet lengths came from PLT markers
	// rather than from parsing every packet. See IndexCost.
	readBytes  int
	totalBytes int
	fromPLT    bool

	// tiles is how many tiles have been opened, resolutions how many
	// resolutions of components their headers give them between them, and
	// described how many packets. See indexTilePackets, which bounds the
	// second by the third.
	tiles       int
	resolutions uint64
	described   uint64

	// tails are the packets the headers describe and the codestream does not
	// reach, one run for each tile that has any. They are not stored: a
	// header describes what it likes, and the packets it describes that are
	// not there would be the whole cost of indexing a file that was cut
	// short. Len counts them, AllAddresses and ExtractPackets list them, and
	// GetPacket answers for them, each from the header's arithmetic.
	tails []absentTail

	// missing is how many packets header describes for the tiles that have
	// no entry in headers: the tiles of the grid the codestream has no
	// tile-part of. It is held at the largest int. They are not stored
	// either, and come after everything else; see countMissing.
	missing int

	// layers is layersDescribed of header.
	layers []int
	// own is the same of the headers of tiles that have progressions of their
	// own, where there are so many that a list is no larger than they are.
	own map[*codestream.Header][]int

	// pos is where the precincts of the tile being read start. One is made for
	// all the tiles, whose headers cannot change what it is made from, and is
	// let go when they have been read.
	pos *posInfo
}

// absentTail is the rest of one tile's packets from the point where the
// codestream stops holding them: every packet of the tile's walk after the
// first from. It goes into the order of the index before entry at.
type absentTail struct {
	at     int
	tile   uint16
	header *codestream.Header
	from   int
	// n is how many packets it is, held at the largest int where the true
	// number passes it.
	n int
}

// IndexCost reports how this index was built: how many bytes of the codestream
// had to be read, out of how many, and whether the packet lengths came from PLT
// markers rather than from walking the packets.
//
// The distinction is the point of PLT. Walking goes through all of the packets,
// because a packet's length is only known once its header is parsed, so read is
// all of the codestream but its EOC marker. With PLT the lengths are listed in
// the tile-part headers, so read is the headers alone — a small constant near
// the front of the file rather than a figure proportional to the image. In a
// file with PLT in some tile-parts only, the packets of the others are walked,
// and of any before them in the same tile.
func (idx *PacketIndex) IndexCost() (read, total int, fromPLT bool) {
	return idx.readBytes, idx.totalBytes, idx.fromPLT
}

// ExtractPackets parses a J2K codestream and returns all packets with their
// data: every packet its headers describe, in the order of AllAddresses. One the
// codestream does not hold whole is in the list with Data of length 0, and no
// packet it does hold is (see GetPacket).
//
// It refuses a codestream cut short with an error that wraps ErrTruncated where
// BuildPacketIndex does. SetDefaultTolerance(Tolerant), which is for the whole
// program, is the way to have the packets before the cut; nothing then reports
// that there was one. A missing tile, or missing tile-parts, are not an error
// either way: their packets are in the list without Data.
//
// That is a Packet for each, whatever the codestream holds, so it refuses a
// codestream that cannot be complete and describes more than 2^22 packets. A
// packet is at least one byte: a codestream with a byte or more for each
// packet its headers describe may be complete, and is never refused for
// their number. BuildPacketIndex indexes what this refuses.
func ExtractPackets(cs []byte) ([]Packet, error) {
	idx, err := BuildPacketIndex(cs)
	if err != nil {
		return nil, err
	}
	if n := idx.Len(); n > len(cs) && n > maxPackets {
		return nil, fmt.Errorf("jpeg2000: the headers describe %d packets, more than the %d returned for a codestream "+
			"that is not complete: they are at least a byte each and the codestream has %d bytes", n, maxPackets, len(cs))
	}

	packets := make([]Packet, 0, idx.Len())
	idx.each(func(addr PacketAddress, entry *packetEntry) {
		var data []byte
		if entry != nil {
			data = entry.data
		}
		packets = append(packets, Packet{Address: addr, Data: append([]byte{}, data...)})
	})
	return packets, nil
}

// BuildPacketIndex parses a J2K codestream and records byte offsets for each
// packet. More memory-efficient than ExtractPackets for large codestreams.
//
// It returns an error wrapping ErrUnsupportedFeature for a codestream that
// uses something this package does not implement and that changes where
// packets are or what their headers hold: an index built past it would name
// the wrong bytes. A feature of ISO/IEC 15444-1 that only changes the decoded
// samples is not refused here, so such a codestream can be indexed though not
// decoded. One that uses another part of the standard than 15444-1 and
// 15444-15 is refused whatever it uses.
//
// A codestream that stops inside its main header, a tile-part header or the
// length a tile-part declares, or inside a packet of one that declares none, is
// refused with an error that wraps ErrTruncated. But for the main header,
// SetDefaultTolerance(Tolerant), which is for the whole program, is the way to
// have it indexed as far as it goes: the index then holds the packets that lie
// wholly before the cut, and nothing reports that there was one.
//
// So is one with a tile-part that ends inside a packet, or short of the packets
// its PLT lists or the next SOP segment counts, where the tile has another
// after it: nothing says which packets those that follow are. A tolerant index
// of such a tile ends at the first packet that is not there.
//
// So is one with SOP segments that are not where its packets end, which is what
// a damaged packet looks like. A tolerant index of its tile ends at the first
// packet that may have been misread. Where the packets are placed by PLT they
// are not read, and damage to one is not seen; nor is damage that leaves every
// packet as long as it was.
//
// One that has no tile-part of a tile, or not the last of the tile-parts a tile
// declares, is not refused for that, whatever the tolerance and though a decode
// may refuse it. The packets that are missing are listed and counted, and that
// Range returns false for them is what says so. Those of a missing tile are the
// ones the main header describes, since what the tile's own headers would have
// changed is not known. A tile that no sample of any component falls in has no
// packets, there or not.
//
// A packet the codestream holds only part of is one it does not hold: Range
// returns false for it and GetPacket no bytes. A codestream whose tile-part lengths were corrected to what remains (ISO/IEC
// 15444-1 B.11) is not cut short, and may end with such a packet.
//
// The index answers for every packet the headers describe, including those a
// codestream that ends early does not reach: Len counts
// them, AllAddresses and ExtractPackets list them, and GetPacket returns no
// bytes for one. They are not stored, and a precinct is set up when a packet
// names it, so the index is built from what the codestream holds.
//
// So a header that describes a great deal over a codestream that holds little
// is indexed, and cheaply. One with more components, or more precincts in a
// resolution, than a PacketAddress can tell apart is refused with an error
// wrapping ErrUnsupportedFeature, and so is one that describes a missing tile
// with more. What such an index may not be asked for cheaply is every
// address: see AllAddresses, and ExtractPackets, which refuses.
//
// One count is still held to a budget. A tile is set up when it is opened,
// up to a hundred bytes for each resolution of each of its components that
// holds samples (40 MiB for 2,048 tiles of 256 components in one resolution)
// and nothing for the others, and a codestream with fewer bytes than its headers describe packets, which cannot be
// complete, is refused when the tiles it opens have more than 2^19
// resolutions of components between them. A missing tile is not set up, and its
// packets are counted by arithmetic, so the budget does not count it.
func BuildPacketIndex(cs []byte) (*PacketIndex, error) {
	if len(cs) == 0 {
		return nil, fmt.Errorf("codestream is empty")
	}
	strict := !tolerant(nil)

	// Parse main header
	mainHeader, headerEnd, err := parseMainHeader(cs)
	if err != nil {
		return nil, fmt.Errorf("parsing main header: %w", err)
	}
	// Refuse what moves packets or reshapes their headers and is not
	// implemented: an index built by reading such a codestream as if it were
	// plain names the wrong bytes for every address after the first
	// difference. What only changes the samples — quantization, a region of
	// interest — does not move a packet, and is not refused here.
	header, err := imageHeader(mainHeader, scopeLayout)
	if err != nil {
		return nil, err
	}

	idx := &PacketIndex{
		header:  header,
		headers: map[uint16]*codestream.Header{},
		addrMap: make(map[PacketAddress]int),
		// The main header had to be read whatever happens; the tile-part
		// headers are added as they are walked.
		readBytes:  headerEnd,
		totalBytes: len(cs),
		fromPLT:    true,
	}

	// Walk tile-parts. A tile's packet sequence runs on from each of its
	// tile-parts into the next, so the walk state is per tile, not per
	// tile-part; walks lists them in the order their tiles first appear.
	walks := map[uint16]*tileWalk{}
	var walkOrder []uint16
	// folds counts the tile-part headers applied, which tileHeaderRefusal
	// bounds: each is applied over every component.
	folds := 0
	pos := headerEnd
	for pos < len(cs) {
		// Less than the smallest tile-part header, an SOT segment and SOD,
		// where a tile-part has to begin.
		if pos+14 > len(cs) && cs[pos] == 0xFF && (pos+1 == len(cs) || cs[pos+1] == 0x90) {
			if strict {
				return nil, tilePartCutError(cs, pos)
			}
			break
		}
		if pos+2 > len(cs) {
			break
		}
		marker := binary.BigEndian.Uint16(cs[pos : pos+2])

		if marker == uint16(codestream.EOC) {
			break
		}

		if marker != uint16(codestream.SOT) {
			return nil, fmt.Errorf("expected SOT marker at offset %d, got 0x%04X", pos, marker)
		}

		// Parse SOT
		sotLen := binary.BigEndian.Uint16(cs[pos+2 : pos+4])
		if sotLen != 10 {
			return nil, fmt.Errorf("unexpected SOT length %d", sotLen)
		}
		tileIndex := binary.BigEndian.Uint16(cs[pos+4 : pos+6])
		tilePartLength := binary.BigEndian.Uint32(cs[pos+6 : pos+10])

		// Psot is the tile-part length including the SOT segment. Zero means
		// "to the end of the codestream" (ISO/IEC 15444-1 A.4.2); taking it
		// literally would leave pos unchanged and loop forever.
		tpStart := pos
		// To the EOC marker and not through it: see lastTilePartEnd.
		tpEnd := lastTilePartEnd(cs)
		if tilePartLength > 0 {
			if uint64(tpStart)+uint64(tilePartLength) < uint64(tpEnd) {
				tpEnd = tpStart + int(tilePartLength)
			}
			if tpEnd <= tpStart {
				return nil, fmt.Errorf("tile-part at offset %d declares length %d, which does not advance",
					pos, tilePartLength)
			}
		}

		// short says the tile-part declares more than the codestream holds,
		// and open that it runs to an EOC marker the codestream does not
		// have, so that only its header and its packets can say whether it
		// lost its end. The decoder judges a cut by the same two.
		short := uint64(tpStart)+uint64(tilePartLength) > uint64(len(cs))
		open := tilePartLength == 0 && tpEnd == len(cs)

		// Skip SOT header to find SOD
		tpHeaderPos := pos + 12 // after SOT marker segment

		// Scan for SOD marker in tile-part header. The scan bound is clamped
		// to the real end of the buffer: Psot is file-supplied and routinely
		// larger than the bytes actually present in a truncated file.
		// Walk the marker segments rather than scanning for the SOD bytes.
		// A PLT body is a list of seven-bit groups with a continuation bit, so
		// it can legitimately contain the two bytes 0xFF93, and a scan would
		// stop inside it and take the rest of the header for pixel data.
		sodPos := -1
		var pltSegs pltList
		for p := tpHeaderPos; p+1 < tpEnd; {
			m := binary.BigEndian.Uint16(cs[p : p+2])
			if m == uint16(codestream.SOD) {
				sodPos = p + 2 // data starts after SOD marker
				break
			}
			// A reserved marker has no segment to step over (A.1).
			if codestream.Marker(m).IsReserved() {
				p += 2
				continue
			}
			if m>>8 != 0xFF {
				return nil, fmt.Errorf("expected a marker in the tile-part header at offset %d, got 0x%04X", p, m)
			}
			if p+4 > tpEnd {
				if short || open {
					break
				}
				return nil, fmt.Errorf("truncated marker segment at offset %d", p)
			}
			segLen := int(binary.BigEndian.Uint16(cs[p+2 : p+4]))
			if segLen < 2 || p+2+segLen > tpEnd {
				if segLen >= 2 && (short || open) {
					break
				}
				return nil, fmt.Errorf("marker segment at offset %d declares %d bytes", p, segLen)
			}
			if m == uint16(codestream.PLT) {
				zplt, lens, err := parsePLT(cs[p+4 : p+2+segLen])
				if err != nil {
					return nil, fmt.Errorf("PLT at offset %d: %w", p, err)
				}
				if err := pltSegs.put(zplt, lens); err != nil {
					return nil, fmt.Errorf("PLT at offset %d: %w", p, err)
				}
			}
			p += 2 + segLen
		}
		pltLens := pltSegs.lengths()
		if sodPos < 0 && (short || open) {
			if strict {
				return nil, tilePartCutError(cs, pos)
			}
			break // the codestream ends inside this header
		}
		if sodPos < 0 || sodPos > tpEnd {
			return nil, fmt.Errorf("no SOD marker found in tile-part at offset %d", pos)
		}
		// Everything before SOD had to be read to find the packets; with PLT
		// that is all that has to be read.
		idx.readBytes += sodPos - tpStart

		// Tile data extends from SOD to end of tile-part
		tileDataEnd := tpEnd

		// Index this tile-part's packets. TNsot says how many tile-parts the
		// tile has, and in the last one every packet the walk has not reached
		// is recorded as absent, as a single tile-part always was. TNsot = 0
		// means the count is not given; such a tile is finished below.
		w := walks[tileIndex]
		if w == nil {
			w = &tileWalk{header: header}
			walks[tileIndex] = w
			walkOrder = append(walkOrder, tileIndex)
		}
		// A tile's tile-parts appear in the order of their TPsot (A.4.2), and
		// a file where one does not is refused as the decoder refuses it.
		// The index used to take them as they came: a tile-part out of its
		// place had its packets numbered on from the ones before it, and a
		// file could repeat one tile-part without end, each making the walk
		// step over every packet already found.
		if tpsot := int(cs[pos+10]); tpsot != w.parts {
			return nil, tilePartOrderError(int(tileIndex), tpsot, w.parts)
		}
		w.parts++
		// What this tile-part's header declares is added to what the tile's
		// earlier ones did: a POC in each lists the tile's progressions in
		// order (A.6.6), and the packets already indexed were walked by the
		// entries that came first, so adding entries never reorders them.
		if sodPos-2 > tpHeaderPos {
			if err := codestream.ParseTilePartHeader(mainHeader, cs[tpHeaderPos:sodPos-2], &w.tph); err != nil {
				return nil, tilePartHeaderError(int(tileIndex), err)
			}
			if w.tph.Overrides() {
				folds++
				if err := tileHeaderRefusal(folds, int(mainHeader.NumComponents), len(cs)); err != nil {
					return nil, err
				}
				th, err := tileHeader(mainHeader, header, &w.tph, int(tileIndex), scopeLayout)
				if err != nil {
					return nil, err
				}
				w.header = th
			}
		}
		if short && strict {
			return nil, tilePartCutError(cs, pos)
		}
		// After the header of the tile's part, so that a codestream that uses
		// what is not implemented is refused for that.
		if err := componentAddressRefusal(header); err != nil {
			return nil, err
		}
		if idx.layers == nil {
			idx.layers = layersDescribed(header, header.CodingStyle.NumResolutions(), int(header.NumComponents))
		}
		tpIdx, tpCount := int(cs[pos+10]), int(cs[pos+11])
		w.finished = tpCount != 0 && tpIdx == tpCount-1
		// The lengths PLT lists have to add up to where the packets are, and
		// in files of four releases of this library they do not: see
		// pltOnTheData.
		useSOP, _ := packetMarkers(w.header.CodingStyle.CodingStyle)
		// The packets of a tile-part are numbered on from the one before it,
		// which can only be done when that one held all of its own.
		if !w.ended && tileDataEnd > sodPos && w.parts > 1 {
			var lost error
			if w.cut || w.missing {
				lost = tilePartShortError(int(tileIndex), w.parts-2)
			} else if useSOP && sopAhead(cs[sodPos:tileDataEnd], w.done) {
				lost = packetsMissingError(int(tileIndex), w.parts-1)
			}
			if lost != nil && strict {
				return nil, lost
			}
			if lost != nil {
				// The tile ends where the packets were lost.
				if !w.cut {
					w.endsOnABoundary()
				}
				idx.giveUp(w)
				w.finished = true
				if err := idx.indexTilePackets(w.header, tileIndex, cs, len(cs), len(cs), nil, w); err != nil {
					return nil, fmt.Errorf("indexing tile %d packets: %w", tileIndex, err)
				}
			}
		}
		// Before any header has shown whether the file has its EPH markers, one
		// that is not there is taken for lost where the tile ends early: in a
		// tile-part the codestream ends inside, or the tile's last when the
		// tile has more than the one packet.
		style := w.header.CodingStyle
		several := style.Layers() > 1 || style.NumResolutions() > 1 || w.header.NumComponents > 1
		if w.eph == ephUnknown && (short || open || w.finished && several) {
			w.eph = ephPresumed
		}
		if short {
			size := int64(tilePartLength) - int64(sodPos-tpStart)
			pltLens = pltOfCutTilePart(pltLens, cs[sodPos:tileDataEnd], w.done, useSOP, size)
		} else {
			pltLens = pltOnTheData(pltLens, cs[sodPos:tileDataEnd], w.done, useSOP)
		}
		if err := idx.indexTilePackets(w.header, tileIndex, cs, sodPos, tileDataEnd, pltLens, w); err != nil {
			return nil, fmt.Errorf("indexing tile %d packets: %w", tileIndex, err)
		}
		if w.lost != nil && strict {
			return nil, w.lost
		}
		if open && w.cut && strict {
			return nil, errPacketCut
		}

		// Advance to next tile-part
		pos = tpEnd
	}

	// A tile whose last tile-part was never seen — TNsot was zero, or the
	// codestream ends early — still has its remaining packets recorded, as
	// absent, so every address a header implies is in the index.
	for _, t := range walkOrder {
		if w := walks[t]; !w.finished {
			w.finished = true
			if err := idx.indexTilePackets(w.header, t, cs, len(cs), len(cs), nil, w); err != nil {
				return nil, fmt.Errorf("indexing tile %d packets: %w", t, err)
			}
		}
	}

	for t, w := range walks {
		idx.headers[t] = w.tailBy
	}
	idx.pos = nil
	idx.listOwn()
	if err := idx.countMissing(); err != nil {
		return nil, err
	}
	return idx, nil
}

// tileWalk is one tile's packet walk, carried from each of its tile-parts into
// the next. The tag trees of the precincts in grid hold inclusion and
// zero-bit-plane state that a later packet's header is coded against, so they
// cannot be rebuilt per tile-part; done is how many packets of the
// progression have been indexed.
//
// tph is what the tile's tile-part headers have declared so far and header is
// the header in force for the tile because of it.
type tileWalk struct {
	grid  *precinctGrid
	done  int
	parts int // how many of the tile's tile-parts have been seen
	// ended says the tile's tail has been noted: nothing after it is a
	// packet of this tile.
	ended    bool
	finished bool // this tile-part is the tile's last
	cut      bool // the last tile-part's data ended inside a packet
	// eph is what the tile's packets have shown of EPH markers; see
	// pktReader.
	eph ephState
	// missing says the last tile-part's data ended between packets, before
	// the last one its PLT lists.
	missing bool
	// unsure are the entries of the packets read since the walk last knew its
	// place by an SOP segment, any of which was misread if it finds the place
	// lost; seen says some packet's own segment has been found, and lost is
	// what is wrong with the tile where one was not where it should be.
	unsure []int
	seen   bool
	lost   error
	// unread are the packets placed by the lengths of a PLT since the last
	// tile-part whose packet headers were read: what those headers say has
	// not been told to grid. See catchUp.
	unread []unreadPacket
	tph    codestream.TilePartHeader
	header *codestream.Header
	// dataBytes is how much tile data the tile's tile-parts have held so far,
	// which bounds the work its POC progressions may ask for.
	dataBytes int
	// counted is how many packets the tile has by the header countedBy, and
	// tailBy the header its tail was noted by, if it has one.
	counted           int
	countedBy, tailBy *codestream.Header
}

// endsOnABoundary is packetLog.endsOnABoundary for the packets of an index.
func (w *tileWalk) endsOnABoundary() {
	if len(w.unsure) == 1 {
		w.unsure = nil
	}
}

// giveUp makes the packets of a tile that may have been misread ones the
// codestream does not hold.
func (idx *PacketIndex) giveUp(walk *tileWalk) {
	for _, i := range walk.unsure {
		idx.entries[i].data, idx.entries[i].offset = nil, 0
	}
	walk.unsure = nil
}

// unreadPacket is a packet the index took from a PLT: which entry it is, and
// the component and precinct as the walk has them, which an address holds in
// fewer bits.
type unreadPacket struct {
	entry      int
	comp, prec int
}

// catchUp reads the headers of the tile's packets that were placed by PLT,
// in order, so that the packets of a tile-part that has none are read against
// the state they were written against. PLT is optional in each tile-part
// (ISO/IEC 15444-1 A.7.3), and a packet header is coded against those of the
// same precinct before it, whichever tile-part they are in. A file whose
// tile-parts all have PLT never comes here.
func (idx *PacketIndex) catchUp(walk *tileWalk) error {
	for _, u := range walk.unread {
		e := &idx.entries[u.entry]
		r := newPktReader(e.data, walk.header)
		err := readPacketInto(r, walk.grid, u.comp, int(e.addr.Resolution), u.prec, int(e.addr.Layer), true)
		idx.readBytes += len(e.data)
		if r.overrun || r.short || (err == nil && r.pos != len(e.data)) {
			return fmt.Errorf("the packet at offset %d is not the %d bytes its PLT lists, "+
				"and a later tile-part has no PLT and has to be read after it", e.offset, len(e.data))
		}
		if err != nil {
			return err
		}
	}
	walk.unread = nil
	return nil
}

// GetPacket returns the packet data for the given address. For a packet the
// headers describe and the codestream does not hold whole it returns no bytes
// and a nil error, and for an address they do not describe, an error.
//
// No bytes always means a packet that is not there. One that is there and
// contributes nothing is a zero bit filled out to a byte (ISO/IEC 15444-1
// B.10.3), with its SOP and EPH markers if it has them, and is returned as
// those bytes. Range says the same without a copy.
func (idx *PacketIndex) GetPacket(addr PacketAddress) ([]byte, error) {
	i, ok := idx.addrMap[addr]
	if !ok {
		// A packet the headers describe and the codestream does not reach
		// has no bytes, and is not an error.
		if idx.describes(addr) {
			return []byte{}, nil
		}
		return nil, fmt.Errorf("packet not found: tile=%d res=%d layer=%d comp=%d prec=%d",
			addr.Tile, addr.Resolution, addr.Layer, addr.Component, addr.Precinct)
	}
	entry := idx.entries[i]
	data := make([]byte, len(entry.data))
	copy(data, entry.data)
	return data, nil
}

// AllAddresses returns all packet addresses in codestream order: every packet
// the headers describe, whether or not the codestream goes on to hold it. The
// packets of tiles the codestream has no tile-part of have no place in that
// order, and come last, by tile.
//
// The slice is as long as Len says, and Len is the headers' to decide. For a
// complete codestream that is no more than its bytes. For one that was cut
// short it is every packet of every tile, and for a header with nothing
// behind it, it is whatever the header declares: 2^31-1 square under the
// smallest precincts describes more packets than any machine holds addresses
// for. BuildPacketIndex does not pay for those and this does, at eight bytes
// an address. A caller that indexes input it did not write should look at Len
// first, and use Range and PacketsForRegion, which cost only the packets the
// codestream holds.
func (idx *PacketIndex) AllAddresses() []PacketAddress {
	addrs := make([]PacketAddress, 0, idx.Len())
	idx.each(func(addr PacketAddress, _ *packetEntry) { addrs = append(addrs, addr) })
	return addrs
}

// Len returns the number of packets in the index: those the codestream holds
// and those its headers describe that it does not, of a tile it has no tile-part
// of too. It is held at the largest int where a header describes more.
func (idx *PacketIndex) Len() int {
	n := len(idx.entries)
	if idx.missing > math.MaxInt-n {
		return math.MaxInt
	}
	n += idx.missing
	for _, t := range idx.tails {
		if t.n > math.MaxInt-n {
			return math.MaxInt
		}
		n += t.n
	}
	return n
}

// each visits every packet of the index in codestream order. entry is nil
// for a packet of a tail, which the codestream does not hold.
func (idx *PacketIndex) each(visit func(addr PacketAddress, entry *packetEntry)) {
	next := 0
	walk := newAbsentWalk(idx.header)
	absent := func(addr PacketAddress) { visit(addr, nil) }
	tailsAt := func(i int) {
		for ; next < len(idx.tails) && idx.tails[next].at == i; next++ {
			walk.each(idx.tails[next], absent)
		}
	}
	for i := range idx.entries {
		tailsAt(i)
		visit(idx.entries[i].addr, &idx.entries[i])
	}
	tailsAt(len(idx.entries))
	if idx.missing == 0 {
		return
	}
	for tile := 0; tile < gridTiles(idx.header); tile++ {
		if idx.lacks(tile) {
			walk.each(absentTail{tile: uint16(tile), header: idx.header}, absent)
		}
	}
}

// gridTiles is how many tiles a header's grid has, at most
// codestream.MaxTiles once the header has been read.
func gridTiles(h *codestream.Header) int {
	return int(h.NumTilesX) * int(h.NumTilesY)
}

// lacks reports whether the codestream has no tile-part of a tile of the grid.
func (idx *PacketIndex) lacks(tile int) bool {
	_, ok := idx.headers[uint16(tile)]
	return !ok
}

// countMissing counts the packets of the tiles the codestream has no tile-part
// of, by the main header, which is the only one there is for them. A tile that
// holds no sample has none.
//
// A header of a few hundred bytes may have 65,535 tiles of 256 components in 33
// resolutions, so no tile is set up for this and the tiles are not gone through
// for each component. How many precincts a tile has across depends on its
// column and how many down on its row, so all the tiles of the grid have between
// them the sum over the columns times the sum over the rows. From that come off
// those of the tiles that are there, which cost their tile-parts to declare.
//
// It refuses what precinctAddressRefusal does. The tile with the most precincts
// is where the column with the most crosses the row with the most, and it is a
// missing one: those that are there have been through precinctAddressRefusal,
// and their headers cannot change the precincts (tileHeader refuses that).
func (idx *PacketIndex) countMissing() error {
	h := idx.header
	nx, ny := int(h.NumTilesX), int(h.NumTilesY)
	present := make([]int, 0, len(idx.headers))
	for t := range idx.headers {
		if int(t) < nx*ny {
			present = append(present, int(t))
		}
	}
	if len(present) == nx*ny {
		return nil
	}
	if err := componentAddressRefusal(h); err != nil {
		return err
	}

	numRes := h.CodingStyle.NumResolutions()
	if idx.layers == nil {
		idx.layers = layersDescribed(h, numRes, int(h.NumComponents))
	}
	columns, rows := make([]int, nx+1), make([]int, ny+1)
	for p := range columns[:nx] {
		columns[p], _, columns[p+1], _ = h.TileBounds(p, 0)
	}
	for q := range rows[:ny] {
		_, rows[q], _, rows[q+1] = h.TileBounds(0, q)
	}
	scratch := make([]int, max(nx, ny)+1)
	across, down := map[uint8][]precinctSum{}, map[uint8][]precinctSum{}
	type layout struct{ dx, dy uint8 }
	precincts := map[layout][]int{} // of the missing tiles, by resolution
	for c, ci := range h.ComponentInfo {
		at := layout{ci.SubsamplingX, ci.SubsamplingY}
		if precincts[at] != nil {
			continue
		}
		if across[at.dx] == nil {
			across[at.dx] = precinctsAlong(columns, scratch, int(at.dx), numRes,
				func(r int) int { ppx, _ := precinctExps(h.CodingStyle, r); return ppx })
		}
		if down[at.dy] == nil {
			down[at.dy] = precinctsAlong(rows, scratch, int(at.dy), numRes,
				func(r int) int { _, ppy := precinctExps(h.CodingStyle, r); return ppy })
		}
		there := make([]uint64, numRes)
		for _, t := range present {
			tx0, ty0, tx1, ty1 := h.TileBounds(t%nx, t/nx)
			for r := numRes - 1; r >= 0; r-- {
				n := precinctCount(h, tx0, ty0, tx1, ty1, c, r)
				if n == 0 {
					break // nor has any below it a sample (B-14)
				}
				there[r] += n
			}
		}
		counts := make([]int, numRes)
		for r := range counts {
			x, y := across[at.dx][r], down[at.dy][r]
			if most := x.most * y.most; most > math.MaxUint16+1 {
				return unsupportedf("addressing more than 65,536 precincts of one resolution (component %d, "+
					"resolution %d of a tile that is not in the codestream has %d: PacketAddress.Precinct is 16 bits)", c, r, most)
			}
			n := x.total * y.total
			n -= there[r]
			counts[r] = int(min(n, uint64(math.MaxInt)))
		}
		precincts[at] = counts
	}

	idx.missing = packetsDescribed(h, numRes, int(h.NumComponents), func(res, comp int) int {
		ci := h.ComponentInfo[comp]
		return precincts[layout{ci.SubsamplingX, ci.SubsamplingY}][res]
	})
	return nil
}

// precinctSum is how many precincts the columns, or the rows, of a tile grid
// have across, or down, at one resolution: together, and the most in one. It is
// below 2^31, which the samples of an image are along either axis.
type precinctSum struct{ total, most uint64 }

// precinctsAlong returns that of each resolution of a component subsampled by d,
// from where the tiles begin and end along the axis on the reference grid. exp
// is the precinct exponent of a resolution, and at is room for as many ends.
//
// The ends at a resolution are half those of the one above (Equation B-14).
// Where a tile's two come together it has no sample there, nor below, and the
// two are made one, so a resolution costs what the tiles that have it do.
func precinctsAlong(edges, at []int, d, numRes int, exp func(res int) int) []precinctSum {
	for i, e := range edges {
		at[i] = ceilDivInt(e, d)
	}
	at = at[:len(edges)]
	sums := make([]precinctSum, numRes)
	for r := numRes - 1; r >= 0; r-- {
		pp := exp(r)
		var s precinctSum
		start, kept := at[0], 1
		at[0] = ceilShift(start, 1)
		for _, end := range at[1:] {
			if end == start {
				continue
			}
			n := uint64(ceilShift(end, pp) - start>>uint(pp))
			s.total += n
			s.most = max(s.most, n)
			at[kept] = ceilShift(end, 1)
			start, kept = end, kept+1
		}
		at, sums[r] = at[:kept], s
	}
	return sums
}

// layersOf is how many layers of a precinct of one resolution of one
// component a tile's walk visits: every layer, or with progression order
// changes as many as the entries that name the resolution and component
// reach (A.6.6).
func layersOf(h *codestream.Header, numRes, numComp, res, comp int) int {
	numLayers := h.CodingStyle.Layers()
	if len(h.ProgressionOrderChanges) == 0 {
		return numLayers
	}
	n := 0
	for _, poc := range h.ProgressionOrderChanges {
		compEnd := int(poc.ComponentEnd)
		if compEnd == 0 || compEnd > numComp {
			compEnd = numComp
		}
		if res >= int(poc.ResolutionStart) && res < min(int(poc.ResolutionEnd), numRes) &&
			comp >= int(poc.ComponentStart) && comp < compEnd {
			n = max(n, min(int(poc.LayerEnd), numLayers))
		}
	}
	return n
}

// packetsDescribed is how many packets a tile's walk visits by its header:
// for each precinct, the layers layersOf gives. It is held at the largest
// int.
//
// The layers are worked out a resolution at a time, the entries taken from
// the most layers down, each giving its count to the components of its
// range that no entry before it reached; next skips those, so a component
// is given its count once. Asking layersOf for each component and
// resolution went through every entry each time: 29,124 entries of 16,384
// components over four tiles kept the index a second.
func packetsDescribed(h *codestream.Header, numRes, numComp int, numPrec func(res, comp int) int) int {
	total := uint64(0)
	eachLayers(h, numRes, numComp, func(r int, layers []int) {
		for c, n := range layers {
			total = addSat(total, mulSat(uint64(numPrec(r, c)), uint64(n)))
		}
	})
	return int(min(total, uint64(math.MaxInt)))
}

// layersDescribed returns the layers of each resolution of each component,
// which layersOf gives one at a time, at comp*numRes+res.
func layersDescribed(h *codestream.Header, numRes, numComp int) []int {
	of := make([]int, numRes*numComp)
	eachLayers(h, numRes, numComp, func(r int, layers []int) {
		for c, n := range layers {
			of[c*numRes+r] = n
		}
	})
	return of
}

// eachLayers visits the resolutions with the layers each component has there.
func eachLayers(h *codestream.Header, numRes, numComp int, visit func(res int, layers []int)) {
	numLayers := h.CodingStyle.Layers()
	pocs := h.ProgressionOrderChanges
	byLayers := make([]int, len(pocs))
	for i := range byLayers {
		byLayers[i] = i
	}
	sort.SliceStable(byLayers, func(a, b int) bool { return pocs[byLayers[a]].LayerEnd > pocs[byLayers[b]].LayerEnd })
	layers := make([]int, numComp)
	next := make([]int, numComp+1)
	find := func(c int) int {
		for next[c] != c {
			next[c] = next[next[c]]
			c = next[c]
		}
		return c
	}
	for r := 0; r < numRes; r++ {
		for c := range layers {
			layers[c] = 0
			if len(pocs) == 0 {
				layers[c] = numLayers
			}
		}
		for c := range next {
			next[c] = c
		}
		for _, i := range byLayers {
			poc := pocs[i]
			compEnd := int(poc.ComponentEnd)
			if compEnd == 0 || compEnd > numComp {
				compEnd = numComp
			}
			if r < int(poc.ResolutionStart) || r >= min(int(poc.ResolutionEnd), numRes) || int(poc.ComponentStart) >= compEnd {
				continue
			}
			n := min(int(poc.LayerEnd), numLayers)
			for c := find(int(poc.ComponentStart)); c < compEnd; c = find(c + 1) {
				layers[c] = n
				next[c] = c + 1
			}
		}
		visit(r, layers)
	}
}

// sameProgressions reports whether two headers of one codestream, the main one
// or a tile's, have the same progressions: a tile's header holds the main one's
// own list unless a tile-part header gives it another (Header.ForTile). Being
// another header is not enough to go through 9,000 progressions again. A
// quantization of its own costs a tile six bytes.
func sameProgressions(a, b *codestream.Header) bool {
	p, q := a.ProgressionOrderChanges, b.ProgressionOrderChanges
	return len(p) == len(q) && (len(p) == 0 || &p[0] == &q[0])
}

// packetsOf is packetsDescribed for a tile that is there. It is worked out once
// for each list of progressions the tile has, and its layers once for all the
// tiles that have the main header's: a tile-part is 14 bytes, and 9,000
// progressions were sorted again for each.
func (idx *PacketIndex) packetsOf(walk *tileWalk, h *codestream.Header, numRes, numComp int) int {
	if walk.countedBy != nil && sameProgressions(walk.countedBy, h) {
		return walk.counted
	}
	walk.countedBy = h
	if !sameProgressions(h, idx.header) {
		walk.counted = packetsDescribed(h, numRes, numComp, walk.grid.count)
		return walk.counted
	}
	total := uint64(0)
	for _, c := range walk.grid.comps {
		for r := c.lowest; r < numRes; r++ {
			total = addSat(total, mulSat(uint64(walk.grid.count(r, c.comp)), uint64(idx.layers[c.comp*numRes+r])))
		}
	}
	walk.counted = int(min(total, uint64(math.MaxInt)))
	return walk.counted
}

// describes reports whether an address that has no entry is a packet all the
// same: one its tile's header describes, or the main header where the tile is
// missing. Every packet the codestream reaches has an entry.
func (idx *PacketIndex) describes(addr PacketAddress) bool {
	h, there := idx.headers[addr.Tile]
	if !there {
		h = idx.header
	}
	numRes, numComp := h.CodingStyle.NumResolutions(), int(h.NumComponents)
	res, comp, tile := int(addr.Resolution), int(addr.Component), int(addr.Tile)
	if tile >= gridTiles(h) || res >= numRes || comp >= numComp {
		return false
	}
	x0, y0, x1, y1 := h.TileBounds(tile%int(h.NumTilesX), tile/int(h.NumTilesX))
	if uint64(addr.Precinct) >= precinctCount(h, x0, y0, x1, y1, comp, res) {
		return false
	}
	if sameProgressions(h, idx.header) {
		return int(addr.Layer) < idx.layers[comp*numRes+res]
	}
	if own := idx.own[h]; own != nil {
		return int(addr.Layer) < own[comp*numRes+res]
	}
	return int(addr.Layer) < layersOf(h, numRes, numComp, res, comp)
}

// listOwn makes own. A tile's header may have 9,000 progressions and more, and
// describes is asked of every packet a progressive decoder is fed. One with
// few is looked through each time: a list for it would be 8,448 numbers for a
// tile-part of 25 bytes.
func (idx *PacketIndex) listOwn() {
	numRes, numComp := idx.header.CodingStyle.NumResolutions(), int(idx.header.NumComponents)
	for _, h := range idx.headers {
		if sameProgressions(h, idx.header) || 4*len(h.ProgressionOrderChanges) < numRes*numComp || idx.own[h] != nil {
			continue
		}
		if idx.own == nil {
			idx.own = map[*codestream.Header][]int{}
		}
		idx.own[h] = layersDescribed(h, numRes, numComp)
	}
}

// describedBy returns the index of a codestream that has none of its packets:
// it says which there are and how many (Len, describes). own holds the headers
// of the tiles that have one of their own. The packets of the others are
// counted by countMissing, whatever the number of the tiles, and no tile is
// gone through for them: a header of 1.6 KB has 65,535 tiles of 256 components
// in 33 resolutions, and looking at each of those for the next packet to wait
// for, through 100 progressions, kept one FeedPacket 50 s (defect 159).
func describedBy(main *codestream.Header, own map[int]*codestream.Header) (*PacketIndex, error) {
	idx := &PacketIndex{header: main, headers: map[uint16]*codestream.Header{}}
	numRes, numComp := main.CodingStyle.NumResolutions(), int(main.NumComponents)
	idx.layers = layersDescribed(main, numRes, numComp)
	of := 0
	for t, h := range own {
		if sameProgressions(h, main) || t >= gridTiles(main) {
			continue
		}
		idx.headers[uint16(t)] = h
		x0, y0, x1, y1 := h.TileBounds(t%int(h.NumTilesX), t/int(h.NumTilesX))
		of = addInt(of, packetsDescribed(h, numRes, numComp, func(res, comp int) int {
			return int(precinctCount(h, x0, y0, x1, y1, comp, res))
		}))
	}
	idx.listOwn()
	if err := idx.countMissing(); err != nil {
		return nil, err
	}
	idx.missing = addInt(idx.missing, of)
	return idx, nil
}

// addInt adds two counts, held at the largest int.
func addInt(a, b int) int { return int(min(addSat(uint64(a), uint64(b)), uint64(math.MaxInt))) }

// parseMainHeader parses the main header from a raw J2K codestream byte slice.
// Returns the parsed header and the byte offset where the first tile-part begins.
func parseMainHeader(cs []byte) (*codestream.Header, int, error) {
	parser := codestream.NewParser(bytes.NewReader(cs))
	header, err := parser.ReadHeader()
	if err != nil {
		return nil, 0, mainHeaderError(err)
	}

	// Calculate main header size by scanning for first SOT
	pos := 2 // skip SOC
	for pos+1 < len(cs) {
		marker := codestream.Marker(binary.BigEndian.Uint16(cs[pos : pos+2]))
		if marker == codestream.SOT {
			return header, pos, nil
		}
		// A marker with no segment behind it, which includes the reserved
		// ones (A.1), is two bytes.
		if !marker.HasLength() {
			pos += 2
			continue
		}
		if pos+3 >= len(cs) {
			break
		}
		segLen := binary.BigEndian.Uint16(cs[pos+2 : pos+4])
		pos += 2 + int(segLen)
	}
	return nil, 0, fmt.Errorf("no SOT marker found in codestream")
}

// indexTilePackets indexes all packets within a tile's data region.
//
// A conforming packet is self-describing: a tag-tree coded header naming the
// code-blocks that contribute, their zero bit-planes and the byte count of
// each, followed by those bytes. Its extent is therefore found by parsing it,
// and the bytes from one packet's start to the next are exactly that packet.
//
// This used to parse a private table that only this library ever wrote, and
// returned empty packets for every conforming codestream.
func (idx *PacketIndex) indexTilePackets(
	header *codestream.Header,
	tileIndex uint16,
	cs []byte,
	dataStart, dataEnd int,
	pltLens []int,
	walk *tileWalk,
) error {
	numComp := int(header.NumComponents)
	numRes := header.CodingStyle.NumResolutions()
	numLayers := header.CodingStyle.Layers()
	var packetErr error

	if numComp <= 0 || len(header.ComponentInfo) != numComp {
		return fmt.Errorf("SIZ declares %d components but carries %d component records",
			header.NumComponents, len(header.ComponentInfo))
	}
	if numRes > codestream.MaxDecompositionLevels+1 {
		return fmt.Errorf("COD declares %d resolution levels, above the %d limit",
			numRes, codestream.MaxDecompositionLevels+1)
	}
	if header.NumTilesX == 0 || header.NumTilesY == 0 {
		return fmt.Errorf("tile grid is %dx%d, must be at least 1x1",
			header.NumTilesX, header.NumTilesY)
	}
	if dataStart < 0 || dataEnd > len(cs) || dataStart > dataEnd {
		return fmt.Errorf("tile data range [%d,%d) is outside the %d-byte codestream",
			dataStart, dataEnd, len(cs))
	}

	// Calculate code-block dimensions. These are clamped by CodeBlockWidth /
	// CodeBlockHeight to the 4..1024 range the standard allows, so the
	// divisions below cannot fault.
	cbWidth := header.CodingStyle.CodeBlockWidth()
	cbHeight := header.CodingStyle.CodeBlockHeight()

	// Calculate tile dimensions
	tileX := int(tileIndex) % int(header.NumTilesX)
	tileY := int(tileIndex) / int(header.NumTilesX)

	tx0, ty0, tx1, ty1 := header.TileBounds(tileX, tileY)

	tileData := cs[dataStart:dataEnd]
	walk.dataBytes += len(tileData)

	// Walk the tile's packets. A conforming packet is self-describing — a
	// tag-tree coded header naming the contributing code-blocks and the byte
	// count of each — so its extent is found by parsing it, and the bytes
	// between one packet's start and the next are exactly that packet.
	//
	// This used to parse a private table this library wrote and no other
	// implementation produces, and returned empty packets for everything else.
	// The tag trees are built on a tile's first tile-part and carried into
	// the rest: see tileWalk.
	if walk.grid == nil {
		// The subband partition is derived from the tile component's absolute
		// coordinates, so subsampling is applied to the tile's corners rather
		// than to its size. See tileBands in subband.go, which the encoder and
		// the tile decoder walk as well.
		compRect := func(c int) (int, int, int, int) {
			comp := header.ComponentInfo[c]
			return ceilDivInt(tx0, int(comp.SubsamplingX)), ceilDivInt(ty0, int(comp.SubsamplingY)),
				ceilDivInt(tx1, int(comp.SubsamplingX)), ceilDivInt(ty1, int(comp.SubsamplingY))
		}

		// What is set up when a tile is opened is its partitions, up to a
		// hundred bytes for each resolution of each component that holds
		// samples, which are the ones counted here. A header may declare
		// 16,384 components and 33 resolutions and a codestream open a tile
		// with every 14 bytes, so the count is taken from the header, over
		// all the tiles opened so far, and a codestream that cannot be
		// complete is held to the budget the decoders hold it to
		// (resolutionRefusal). A prefix of a real file is far inside it.
		resolutions, precincts := tileResolutions(header, tx0, ty0, tx1, ty1)
		idx.tiles++
		idx.resolutions = addSat(idx.resolutions, resolutions)
		idx.described = addSat(idx.described, mulSat(precincts, uint64(numLayers)))
		if err := resolutionRefusal(idx.tiles, idx.resolutions, idx.described, len(cs)); err != nil {
			return err
		}
		if err := precinctAddressRefusal(header, int(tileIndex), tx0, ty0, tx1, ty1); err != nil {
			return err
		}

		walk.grid = newPrecinctGrid(numComp, numRes, cbWidth, cbHeight,
			func(c int) (int, int, int, int, bool) {
				cx0, cy0, cx1, cy1 := compRect(c)
				return cx0, cy0, cx1, cy1, true
			},
			func(r int) (int, int) { return precinctExps(header.CodingStyle, r) })
		if eagerPrecincts {
			walk.grid.buildAll()
		}
	}
	grid := walk.grid

	reader := newPktReader(tileData, header)
	reader.eph = walk.eph
	defer func() { walk.eph = reader.eph }()
	walk.cut, walk.missing = false, false

	// Where the next packet begins when the lengths come from PLT, and which
	// entry this tile-part's first packet is, so the two stay aligned.
	pltPos := 0
	firstEntry := len(idx.entries)
	if len(pltLens) == 0 && dataEnd > dataStart {
		// One tile-part without PLT means the index as a whole was not built
		// from the markers, whatever the others carry.
		idx.fromPLT = false
		if err := idx.catchUp(walk); err != nil {
			return err
		}
	}

	// Generate packet addresses in progression order and record each packet's
	// own bytes.
	if idx.pos == nil {
		idx.pos = headerPosInfo(header, 0, 0, 0, 0, numComp, numRes)
	}
	idx.pos.moveTo(tx0, ty0, tx1, ty1)

	// The SOP segments of the data say where packets begin, as they do for a
	// decode (sopWalk). Where one is not where the packets read so far end, one
	// of those was misread, and which are the packets after it is not known:
	// the tile ends at the first that may be wrong. Packets placed by PLT are
	// not read, and are where it says.
	useSOP := reader.useSOP && len(pltLens) == 0
	sops := sopWalk{r: reader, limit: -1, seq: walk.done}
	if useSOP {
		sops.total = idx.packetsOf(walk, header, numRes, numComp)
	}
	lose := func() {
		walk.lost = placeLostError(int(tileIndex), max(sops.seq-1, 0))
		idx.giveUp(walk)
		reader.overrun = true
	}

	addPacket := func(l, r, c, p int) {
		addr := PacketAddress{
			Tile:       tileIndex,
			Resolution: uint8(r),
			Layer:      uint16(l),
			Component:  uint8(c),
			Precinct:   uint16(p),
		}
		var data []byte
		var off int

		if len(pltLens) > 0 {
			// PLT listed this packet's length, so its position follows by
			// summation and no packet header has to be parsed at all. This is
			// the whole reason the marker exists: the walk below needs every
			// preceding packet, this needs none of them.
			n := len(idx.entries) - firstEntry
			if n < len(pltLens) && !reader.overrun {
				want := pltLens[n]
				// Held against what is left of the tile-part, and not added
				// to the position: see readPacketBody, which had the same sum.
				if want >= 0 && want <= len(tileData)-pltPos {
					data = tileData[pltPos : pltPos+want]
					off = dataStart + pltPos
					pltPos += want
					if want > 0 {
						walk.unread = append(walk.unread, unreadPacket{entry: len(idx.entries), comp: c, prec: p})
					}
				} else {
					walk.cut = pltPos < len(tileData)
					walk.missing = !walk.cut
					reader.overrun = true
				}
			}
		} else if p < grid.count(r, c) && !reader.overrun && reader.pos < len(tileData) {
			if useSOP {
				sops.place()
				if sops.known {
					walk.unsure, walk.seen = nil, true
				}
				if sops.gone && sops.onSegment {
					walk.endsOnABoundary()
				}
			}
			from := reader.pos
			var err error
			if !sops.gone {
				err = readPacketInto(reader, grid, c, r, p, l, true)
			}
			switch {
			case sops.gone || useSOP && sops.misread(from, err):
				lose()
			case reader.overrun || reader.short || reader.unfinished:
				// The data ends inside this packet, and what follows the cut
				// is the rest of it and not another packet.
				reader.overrun, walk.cut = true, true
				if useSOP && endsInSOP(tileData[from:]) {
					walk.endsOnABoundary()
				}
			case err != nil:
				// A packet that does not parse ends the walk: the position of
				// every packet after it is unknown. One this reader does not
				// implement is reported rather than indexed as absent.
				reader.overrun = true
				if errors.Is(err, ErrUnsupportedFeature) && packetErr == nil {
					packetErr = err
				}
			default:
				data = tileData[from:reader.pos]
				off = dataStart + from
				if useSOP {
					walk.unsure = append(walk.unsure, len(idx.entries))
				}
			}
		}
		entryIdx := len(idx.entries)
		idx.entries = append(idx.entries, packetEntry{
			addr: addr, data: data, offset: off,
		})
		idx.addrMap[addr] = entryIdx
	}

	// Precinct is a real coordinate now: with an explicit partition a
	// resolution holds many packets, each covering one region of the image,
	// which is what makes a byte range spatially addressable.
	numPrec := grid.count

	// Resume where this tile's previous tile-part stopped, and stop where this
	// one's data does: no packet straddles a tile-part boundary, so the next
	// packet is the next tile-part's first. Where the tile's last tile-part
	// stops, whatever the header still describes is the tile's tail: it is
	// noted, and counted, and not walked.
	if walk.ended {
		return nil
	}
	seq := 0
	exhausted := func() bool {
		if len(pltLens) > 0 {
			return len(idx.entries)-firstEntry >= len(pltLens)
		}
		return reader.overrun || reader.pos >= len(tileData)
	}
	err := forEachTilePacket(header, numRes, numComp, numPrec, idx.pos, pocBudget(walk.dataBytes), func(l, r, c, p int) bool {
		if seq < walk.done {
			seq++
			return true
		}
		if exhausted() {
			return false
		}
		addPacket(l, r, c, p)
		seq++
		walk.done = seq
		return packetErr == nil
	})
	if packetErr != nil {
		return packetErr
	}
	if err != nil {
		return err
	}
	if len(pltLens) == 0 {
		idx.readBytes += min(reader.pos, len(tileData))
	}
	// All the tile's packets have been read and there is more: with SOP, that is
	// a last packet read for less than it is.
	// One byte of the EOC marker a cut left is not.
	left := tileData[min(reader.pos, len(tileData)):]
	if useSOP && walk.seen && !reader.overrun && walk.done >= sops.total && len(left) > 0 && !bytes.Equal(left, []byte{0xFF}) {
		lose()
	}
	if walk.lost != nil {
		walk.finished = true // the tile ends where the damage is
	}
	if walk.finished {
		walk.ended, walk.tailBy = true, header
		if n := idx.packetsOf(walk, header, numRes, numComp) - walk.done; n > 0 {
			idx.tails = append(idx.tails, absentTail{at: len(idx.entries), tile: tileIndex, header: header, from: walk.done, n: n})
		}
	}
	return nil
}

// componentAddressRefusal refuses, by name, a codestream with more components
// than PacketAddress.Component can tell apart, and precinctAddressRefusal a
// tile that has a resolution with more precincts than PacketAddress.Precinct
// can. Their numbers used to be cut to fit, so that two packets had one address
// and an index returned either for it: 88 of the 600 packets of a file of 300
// components were another's.
func componentAddressRefusal(h *codestream.Header) error {
	if n := int(h.NumComponents); n > math.MaxUint8+1 {
		return unsupportedf("addressing the packets of more than 256 components (%d here: PacketAddress.Component is 8 bits)", n)
	}
	return nil
}

func precinctAddressRefusal(h *codestream.Header, tile, tx0, ty0, tx1, ty1 int) error {
	for c := 0; c < int(h.NumComponents); c++ {
		if precinctCount(h, tx0, ty0, tx1, ty1, c, h.CodingStyle.NumResolutions()-1) == 0 {
			continue // no sample at the highest resolution, and none below
		}
		for r := 0; r < h.CodingStyle.NumResolutions(); r++ {
			if n := precinctCount(h, tx0, ty0, tx1, ty1, c, r); n > math.MaxUint16+1 {
				return unsupportedf("addressing more than 65,536 precincts of one resolution (tile %d, component %d, "+
					"resolution %d has %d: PacketAddress.Precinct is 16 bits)", tile, c, r, n)
			}
		}
	}
	return nil
}

// addSat and mulSat are a+b and a*b, held at the largest uint64 where the
// true result passes it.
func addSat(a, b uint64) uint64 {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return math.MaxUint64
	}
	return sum
}

func mulSat(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	if hi != 0 {
		return math.MaxUint64
	}
	return lo
}

// ceilDivInt returns ceil(a/b) for a >= 0 and b >= 1, and 0 for a divisor
// that is not positive. It does not form a+b-1: see codestream.CeilShift.
func ceilDivInt(a, b int) int {
	if b <= 0 {
		return 0
	}
	return codestream.CeilDiv(a, b)
}

// Range returns where one packet sits in the codestream, without copying it.
// A caller planning reads over a network wants this rather than GetPacket.
//
// It returns false for a packet the codestream does not hold whole, and for an
// address its headers do not describe. When it returns true the length is at
// least 1, for an empty packet too.
func (idx *PacketIndex) Range(addr PacketAddress) (PacketRange, bool) {
	i, ok := idx.addrMap[addr]
	if !ok {
		return PacketRange{}, false
	}
	e := idx.entries[i]
	if len(e.data) == 0 {
		return PacketRange{}, false
	}
	return PacketRange{Offset: e.offset, Length: len(e.data)}, true
}

// PacketsForRegion returns the addresses of the packets the codestream holds
// that a decode of an area of the image needs, at resolution levels up to and
// including maxRes, in codestream order. Range has each one's bytes.
//
// The area is [x0, x1) x [y0, y1), the same rectangle Config.DecodeArea takes:
// counted from the image's upper left corner wherever the codestream puts that on
// its reference grid, and in samples of the whole image whatever maxRes
// is. The part of it outside the image is ignored, and there are no packets for
// one that is empty or wholly outside. maxRes below zero means every resolution;
// maxRes n is a decode with a Config.ReduceResolution of the levels above it.
//
// A decode of the area from these packets alone, any others being empty, gives
// the samples a decode of the whole codestream does. Those are the packets of
// the precincts the area lies in and of the ones around it that the wavelet
// filter reaches into, at every resolution below as well: two samples a level
// for the reversible filter and four for the irreversible.
//
// This is what a precinct partition is for. Without one a resolution holds a
// single packet spanning the whole image, so every query returns everything
// and the answer is useless; with one the returned packets are a small subset
// and a viewport can be fetched without reading the rest of the file.
func (idx *PacketIndex) PacketsForRegion(x0, y0, x1, y1, maxRes int) []PacketAddress {
	h := idx.header
	ox, oy := int(h.ImageXOffset), int(h.ImageYOffset)
	x0, y0 = max(x0, 0), max(y0, 0)
	x1, y1 = min(x1, int(h.ImageWidth)-ox), min(y1, int(h.ImageHeight)-oy)
	if x1 <= x0 || y1 <= y0 {
		return nil
	}
	area := regionArea{x0: ox + x0, y0: oy + y0, x1: ox + x1, y1: oy + y1, maxRes: maxRes}

	type resolution struct {
		tile      uint16
		comp, res uint8
	}
	needed := map[resolution]precinctRect{}
	var out []PacketAddress
	for _, e := range idx.entries {
		if maxRes >= 0 && int(e.addr.Resolution) > maxRes || len(e.data) == 0 {
			continue
		}
		at := resolution{e.addr.Tile, e.addr.Component, e.addr.Resolution}
		rect, ok := needed[at]
		if !ok {
			rect = area.precincts(idx.headers[at.tile], int(at.tile), int(at.comp), int(at.res))
			needed[at] = rect
		}
		if rect.has(int(e.addr.Precinct)) {
			out = append(out, e.addr)
		}
	}
	return out
}

// regionArea is an area on the reference grid, and the highest resolution it
// is to be decoded at, below zero for the highest there is.
type regionArea struct {
	x0, y0, x1, y1, maxRes int
}

// precinctRect is a rectangle of the precincts of one resolution of a
// tile-component, which is wide across.
type precinctRect struct {
	p0, q0, p1, q1, wide int
}

func (r precinctRect) has(prec int) bool {
	return r.wide > 0 && prec%r.wide >= r.p0 && prec%r.wide < r.p1 && prec/r.wide >= r.q0 && prec/r.wide < r.q1
}

// precincts returns the precincts of resolution res of a component of a tile
// that the samples of the area are made from.
//
// The samples wanted at the resolution the decode ends at are made from
// coefficients of that resolution up to the filter's reach on either side, and
// from samples of the resolution below at every other place among them (F.3);
// those are what is wanted there, and so on down. A coefficient of a detail
// subband lies in the precinct its place among the resolution's samples does
// (B.6).
func (a regionArea) precincts(h *codestream.Header, tile, comp, res int) precinctRect {
	numRes := h.CodingStyle.NumResolutions()
	top := numRes - 1
	if a.maxRes >= 0 {
		top = min(top, a.maxRes)
	}
	reach := 4
	if h.CodingStyle.IsReversible() {
		reach = 2
	}
	tx0, ty0, tx1, ty1 := h.TileBounds(tile%int(h.NumTilesX), tile/int(h.NumTilesX))
	ci := h.ComponentInfo[comp]
	dx, dy := int(ci.SubsamplingX), int(ci.SubsamplingY)
	cx0, cy0, cx1, cy1 := ceilDivInt(tx0, dx), ceilDivInt(ty0, dy), ceilDivInt(tx1, dx), ceilDivInt(ty1, dy)
	ppx, ppy := precinctExps(h.CodingStyle, res)

	// along works one axis: the area's ends, the component's and its
	// subsampling, and the precinct exponent.
	along := func(a0, a1, c0, c1, d, pp int) (first, end, count int) {
		down := numRes - 1 - top
		// The first and last columns of the image as reduced, and the samples
		// of the component that cover them.
		lo, hi := ceilShift(a0, down)/d, (ceilShift(a1, down)-1)/d+1
		for r := top; ; r-- {
			r0, r1 := ceilShift(c0, numRes-1-r), ceilShift(c1, numRes-1-r)
			lo, hi = max(lo, r0), min(hi, r1)
			if hi <= lo {
				return 0, 0, 0
			}
			if r > 0 {
				lo = max(lo-reach, r0)
				if hi > r1-reach {
					hi = r1
				} else {
					hi += reach
				}
			}
			if r == res {
				base := r0 >> uint(pp)
				return lo>>uint(pp) - base, ceilShift(hi, pp) - base, ceilShift(r1, pp) - base
			}
			lo, hi = ceilShift(lo, 1), ceilShift(hi, 1)
		}
	}
	p0, p1, wide := along(a.x0, a.x1, cx0, cx1, dx, ppx)
	q0, q1, high := along(a.y0, a.y1, cy0, cy1, dy, ppy)
	if wide == 0 || high == 0 {
		return precinctRect{}
	}
	return precinctRect{p0: p0, q0: q0, p1: p1, q1: q1, wide: wide}
}
