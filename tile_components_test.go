package jpeg2000

import (
	"testing"

	"github.com/mrjoshuak/go-jpeg2000/internal/codestream"
)

// TestTheComponentsOfATileAreAskedForOnce counts how often a walk of a tile's
// packets looks at a resolution of a component.
func TestTheComponentsOfATileAreAskedForOnce(t *testing.T) {
	const numRes, layers, most = 6, 300, 100
	for _, order := range []codestream.ProgressionOrder{codestream.LRCP, codestream.RLCP} {
		for _, numComp := range []int{1, 40} {
			for _, there := range []int{0, 1} { // components with a precinct, at the last resolution
				h := &codestream.Header{}
				h.CodingStyle.NumLayers, h.CodingStyle.ProgressionOrder = layers, uint8(order)
				asked, visited := 0, 0
				err := forEachTilePacket(h, numRes, numComp, func(res, c int) int {
					asked++
					if res == numRes-1 && c < there {
						return 1
					}
					return 0
				}, nil, 4096, func(l, res, c, p int) bool {
					visited++
					return visited < most
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("order %d, %d of %d components: asked %d times for %d packets", order, there, numComp, asked, visited)
				if want := most * there; visited != want || asked > numRes*numComp+2*want {
					t.Errorf("order %d, %d of %d components: %d packets visited and %d resolutions asked, want %d and at most %d",
						order, there, numComp, visited, asked, want, numRes*numComp+2*want)
				}
			}
		}
	}
}
