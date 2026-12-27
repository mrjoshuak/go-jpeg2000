package codestream

import "fmt"

// ReadTilePartHeader reads a tile-part header from the parser's stream: the
// SOT marker segment's fields, the marker itself already consumed, and then
// the marker segments up to SOD.
//
// It is defined here and not in parser.go because only tests read a tile-part
// header this way. The decoder finds each tile-part by its Psot, so it has the
// header's bytes in hand and gives them to ParseTilePartHeader; nothing it
// exports reads one from a stream. The tests that do are the ones that hand
// the segment readers a stream cut short at every byte.
func (p *Parser) ReadTilePartHeader() (*TilePartHeader, error) {
	sot, err := p.readSegment("SOT")
	if err != nil {
		return nil, err
	}
	if sot.size != 10 {
		return nil, fmt.Errorf("invalid SOT length: %d", sot.size)
	}

	tph := &TilePartHeader{
		ComponentCodingStyles: make(map[uint16]CodingStyleComponent),
		ComponentQuantization: make(map[uint16]QuantizationComponent),
	}

	// Isot, Psot, TPsot and TNsot are stepped over: the decoder reads them
	// from the bytes it holds, and a TilePartHeader has no place for them.

	// Read tile-part header markers until SOD
	for {
		marker, err := p.readMarker()
		if err != nil {
			return nil, err
		}
		if marker == SOD {
			return tph, nil
		}
		if err := p.readTilePartSegment(tph, marker); err != nil {
			return nil, err
		}
	}
}
