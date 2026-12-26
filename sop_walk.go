package jpeg2000

import "encoding/binary"

// sopWalk keeps a tile's packet walk in its place by the SOP marker segments
// the tile's data holds.
//
// An SOP segment "marks the beginning of a packet within a codestream", and
// its Nsop is the "packet sequence number. The first packet in a coded tile
// is assigned the value zero. For every successive packet in this coded tile
// this number is incremented by one. When the maximum number is reached, the
// number rolls over to zero" (ISO/IEC 15444-1 A.8.1). Not every packet has
// one: "each packet in any given tile-part may or may not be appended with
// an SOP marker segment. However, whether or not the SOP marker segment is
// used, the count in the Nsop is incremented for each packet."
//
// Two things follow, and they are all this goes by. A segment with the number
// n is in front of packet n of the tile and no other. And no packet holds a
// segment inside it, since a marker code does not occur in a packet's header
// or its body: the next segment in the data is in front of a later packet.
// So a packet with no segment in front of it is read where the walk stands,
// which says nothing against the place. What says the place is lost is a
// segment with a number the walk does not expect: one for this packet that
// the walk is not standing on, one for a later packet that it is standing
// on, or one that the packet just read ran across. The walk then goes on at
// that segment, with the packet it names, and the packets between are not
// read.
//
// Before this the test was whether a packet had a segment in front of it at
// all, once the tile had shown one: a packet without was taken for a lost
// place, and the walk scanned on to the next segment. That holds for a writer
// that puts a segment in front of every packet, as OpenJPEG and this library
// do, and it read a file with segments in front of some packets as damaged:
// OpenJPEG's own file with one in front of every other packet came back with
// 1,914 of its 1,920 samples wrong and no error.
type sopWalk struct {
	r *pktReader
	// seq is the number of the next packet of the tile: every packet counts,
	// with a segment or without.
	seq int
	// skipTo is the number of the packet the walk goes on at after a place
	// was lost; the packets before it are not read.
	skipTo int
	// limit is where the next segment after the packet being read begins, or
	// -1: the packet's bytes end at or before it.
	limit int
	// found is the last segment a search turned up, and none that a search
	// ran to the end of the data and found nothing, after which there is
	// nothing to find.
	found    int
	foundNum uint16
	have     bool
	none     bool
	// resyncs counts the places lost and found again.
	resyncs int
}

// next returns the first SOP segment that begins at or after from and is
// wholly in the data, and its Nsop. Searches go forward, so the data is read
// through once however many packets ask.
func (w *sopWalk) next(from int) (pos int, num uint16, ok bool) {
	if w.have && w.found >= from {
		return w.found, w.foundNum, true
	}
	if w.none {
		return 0, 0, false
	}
	d := w.r.data
	for p := from; p >= 0 && p <= len(d)-sopSegmentLen; p++ {
		if d[p] == 0xFF && d[p+1] == 0x91 && d[p+2] == 0 && d[p+3] == 4 {
			w.found, w.foundNum, w.have = p, binary.BigEndian.Uint16(d[p+4:]), true
			return w.found, w.foundNum, true
		}
	}
	w.have, w.none = false, true
	return 0, 0, false
}

// ahead returns the first segment at or after from whose packet is number k
// or a later one, and how many later: a segment of a packet the walk has
// counted already is passed over. passed reports that one was.
func (w *sopWalk) ahead(from, k int) (pos, later int, passed, ok bool) {
	for {
		q, n, found := w.next(from)
		if !found {
			return 0, 0, passed, false
		}
		// Nsop is the packet's number in sixteen bits, so the difference in
		// sixteen bits is how far ahead the segment's packet is; more than
		// half the range ahead is behind.
		if d := int(n - uint16(k)); d < 1<<15 {
			return q, d, passed, true
		}
		passed = true
		from = q + sopSegmentLen
	}
}

// jump puts the reader on the segment at pos, to go on with the packet
// numbered k, and counts the place as lost and found.
func (w *sopWalk) jump(pos, k int) {
	r := w.r
	r.pos, r.bitCnt, r.lastFF, r.overrun = pos, 0, false, false
	w.skipTo = k
	w.resyncs++
}

// place is called for each packet of the tile in turn, before it is read. It
// reports whether the packet is to be read where the reader then stands;
// false is a packet lost with the place, which is not read.
func (w *sopWalk) place() bool {
	k := w.seq
	w.seq++
	if k < w.skipTo {
		return false
	}
	r := w.r
	w.limit = -1
	q, later, passed, ok := w.ahead(r.pos, k)
	if !ok {
		return true // no segment to go by: the packet is read where the walk stands
	}
	if q > r.pos && later > 0 && !passed {
		// The next segment is a later packet's, so this packet has none, and
		// it ends before that segment begins.
		w.limit = q
		return true
	}
	if q != r.pos || later > 0 {
		// The segment is this packet's and the walk is not on it, or a later
		// packet's and the walk has nothing before it for the packets
		// between.
		w.jump(q, k+later)
		if later > 0 {
			return false
		}
	}
	// On this packet's own segment. It ends before the next one begins.
	if q2, _, ok := w.next(q + sopSegmentLen); ok {
		w.limit = q2
	}
	return true
}

// stepOver leaves the packet place put the reader on unread: the walk goes on
// at the next segment of a packet still to come, or where the data ends. The
// packets between, which have no segment, are lost with it. The place is not,
// so this is no resynchronization.
func (w *sopWalk) stepOver() {
	q, later, _, ok := w.ahead(w.r.pos+1, w.seq)
	if !ok {
		w.r.pos = len(w.r.data)
		return
	}
	w.r.pos, w.skipTo = q, w.seq+later
}

// overran reports that the packet just read reached past the next segment,
// which no packet does: its header was not what was read.
func (w *sopWalk) overran() bool {
	return w.limit >= 0 && w.r.pos > w.limit
}

// recover is called when the packet that began at start could not be read,
// or was read past the next segment. It puts the reader on the next segment
// of a packet still to come and reports whether there is one.
func (w *sopWalk) recover(start int) bool {
	from := start + 1
	if _, _, ok := w.next(start); ok && w.found == start {
		from = start + sopSegmentLen
	}
	q, later, _, ok := w.ahead(from, w.seq)
	if !ok {
		return false
	}
	w.jump(q, w.seq+later)
	return true
}
