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

// Channel types and associations of a channel definition box, I.5.3.6
// Tables I.16 and I.17.
const (
	ChannelColor         = 0
	ChannelOpacity       = 1
	ChannelPremultiplied = 2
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
