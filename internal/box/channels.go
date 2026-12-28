package box

// The three boxes of a JP2 header that say what the codestream's components
// become: the palette box (ITU-T T.800 I.5.3.4), the component mapping box
// (I.5.3.5) and the channel definition box (I.5.3.6).
//
// Every count here is read from the file. Each parser holds the count against
// the bytes the box has before it makes anything sized by it, so what a parse
// allocates follows from the length of the box and not from what the box
// claims.

import (
	"encoding/binary"
	"fmt"
)

// Palette box limits, I.5.3.4: NE is 1 to 1024, and a column's depth is 1 to
// 38 bits.
const (
	maxPaletteEntries = 1024
	maxPaletteDepth   = 38
)

// PaletteBox is a parsed palette box of len(Depth) columns. Entries[c][e] is
// entry e of column c, as stored: a signed column's values are not
// sign-extended.
type PaletteBox struct {
	Depth   []int
	Signed  []bool
	Entries [][]uint64
}

// ParsePalette parses the contents of a palette box.
//
// Each entry of a column is stored in the fewest whole bytes that hold its
// depth, big-endian. Bytes after the last entry are ignored, as OpenJPEG
// ignores them.
func ParsePalette(data []byte) (*PaletteBox, error) {
	if len(data) < 3 {
		return nil, fmt.Errorf("jpeg2000: the palette box (pclr) is %d bytes, and its counts alone take 3", len(data))
	}
	ne := int(binary.BigEndian.Uint16(data[0:2]))
	npc := int(data[2])
	if ne < 1 || ne > maxPaletteEntries {
		return nil, fmt.Errorf("jpeg2000: the palette box (pclr) has %d entries; T.800 I.5.3.4 allows 1 to %d",
			ne, maxPaletteEntries)
	}
	if npc < 1 {
		return nil, fmt.Errorf("jpeg2000: the palette box (pclr) has no columns")
	}
	if len(data)-3 < npc {
		return nil, fmt.Errorf("jpeg2000: the palette box (pclr) is %d bytes, too few for the depths of its %d columns",
			len(data), npc)
	}
	p := &PaletteBox{Depth: make([]int, npc), Signed: make([]bool, npc)}
	row := 0
	for c := 0; c < npc; c++ {
		b := data[3+c]
		p.Depth[c] = int(b&0x7F) + 1
		p.Signed[c] = b&0x80 != 0
		if p.Depth[c] > maxPaletteDepth {
			return nil, fmt.Errorf("jpeg2000: column %d of the palette box (pclr) is %d bits deep; T.800 I.5.3.4 allows %d",
				c, p.Depth[c], maxPaletteDepth)
		}
		row += (p.Depth[c] + 7) / 8
	}
	body := data[3+npc:]
	// row is at most 255 columns of 5 bytes and ne at most 1024, so the
	// product fits any int.
	if len(body) < ne*row {
		return nil, fmt.Errorf("jpeg2000: the palette box (pclr) holds %d bytes of entries, and %d entries of %d columns need %d",
			len(body), ne, npc, ne*row)
	}
	p.Entries = make([][]uint64, npc)
	for c := range p.Entries {
		p.Entries[c] = make([]uint64, ne)
	}
	pos := 0
	for e := 0; e < ne; e++ {
		for c := 0; c < npc; c++ {
			n := (p.Depth[c] + 7) / 8
			var v uint64
			for _, b := range body[pos : pos+n] {
				v = v<<8 | uint64(b)
			}
			if v>>p.Depth[c] != 0 {
				return nil, fmt.Errorf("jpeg2000: entry %d of column %d of the palette box (pclr) is 0x%X, more than the "+
					"column's %d bits; T.800 I.5.3.4 pads a value with zeros", e, c, v, p.Depth[c])
			}
			p.Entries[c][e] = v
			pos += n
		}
	}
	return p, nil
}

// ComponentMapping is one channel of a component mapping box: the codestream
// component it comes from, whether that component is used as it is (Type 0)
// or as an index into the palette (Type 1), and, for an index, the palette
// column that gives the channel's values.
type ComponentMapping struct {
	Component uint16
	Type      uint8
	Column    uint8
}

// ParseComponentMap parses the contents of a component mapping box: one
// four-byte record a channel, as many as the box has room for.
func ParseComponentMap(data []byte) ([]ComponentMapping, error) {
	if len(data) == 0 || len(data)%4 != 0 {
		return nil, fmt.Errorf("jpeg2000: the component mapping box (cmap) is %d bytes; it holds 4 for each channel", len(data))
	}
	m := make([]ComponentMapping, len(data)/4)
	for i := range m {
		r := data[4*i:]
		m[i] = ComponentMapping{Component: binary.BigEndian.Uint16(r[0:2]), Type: r[2], Column: r[3]}
	}
	return m, nil
}

// Channel types and associations of a channel definition box, I.5.3.6
// Tables I.16 and I.17. ChannelApplication is of a JPH file alone (ISO/IEC
// 15444-15 D.6.3 Table D.4); see FileTypeBox.HasApplicationColor.
const (
	ChannelColor         = 0
	ChannelOpacity       = 1
	ChannelPremultiplied = 2
	ChannelApplication   = 3
	ChannelUnspecified   = 65535
	AssocWholeImage      = 0
	AssocNone            = 65535
)

// ChannelDefinition is one record of a channel definition box: a channel, its
// type, and the color it is associated with, numbered from 1, or
// AssocWholeImage or AssocNone.
type ChannelDefinition struct {
	Channel uint16
	Type    uint16
	Assoc   uint16
}

// ParseChannelDef parses the contents of a channel definition box. Bytes
// after the last record are ignored, as OpenJPEG ignores them.
func ParseChannelDef(data []byte) ([]ChannelDefinition, error) {
	if len(data) < 2 {
		return nil, fmt.Errorf("jpeg2000: the channel definition box (cdef) is %d bytes, and its count alone takes 2", len(data))
	}
	n := int(binary.BigEndian.Uint16(data[0:2]))
	if n == 0 {
		return nil, fmt.Errorf("jpeg2000: the channel definition box (cdef) defines no channels")
	}
	if (len(data)-2)/6 < n {
		return nil, fmt.Errorf("jpeg2000: the channel definition box (cdef) is %d bytes, and its %d records need %d",
			len(data), n, 2+6*n)
	}
	defs := make([]ChannelDefinition, n)
	for i := range defs {
		r := data[2+6*i:]
		defs[i] = ChannelDefinition{
			Channel: binary.BigEndian.Uint16(r[0:2]),
			Type:    binary.BigEndian.Uint16(r[2:4]),
			Assoc:   binary.BigEndian.Uint16(r[4:6]),
		}
	}
	return defs, nil
}

// ChannelDefBytes returns the contents of a channel definition box holding
// defs, in order.
func ChannelDefBytes(defs []ChannelDefinition) []byte {
	data := make([]byte, 2+6*len(defs))
	binary.BigEndian.PutUint16(data[0:2], uint16(len(defs)))
	for i, d := range defs {
		r := data[2+6*i:]
		binary.BigEndian.PutUint16(r[0:2], d.Channel)
		binary.BigEndian.PutUint16(r[2:4], d.Type)
		binary.BigEndian.PutUint16(r[4:6], d.Assoc)
	}
	return data
}
