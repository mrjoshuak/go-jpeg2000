// Package dwt implements the Discrete Wavelet Transform for JPEG 2000.
//
// JPEG 2000 uses two wavelet filters:
// - 5-3 reversible (lossless): integer arithmetic
// - 9-7 irreversible (lossy): floating-point arithmetic
//
// Both use lifting-based implementations for efficiency.
package dwt

import (
	"sync"
)

// Buffer pools for temporary storage to reduce allocations
var (
	intBufPool = sync.Pool{
		New: func() interface{} {
			buf := make([]int32, 4096)
			return &buf
		},
	}
	floatBufPool = sync.Pool{
		New: func() interface{} {
			buf := make([]float64, 4096)
			return &buf
		},
	}
)

// getIntBuf returns a buffer of at least size n from the pool.
func getIntBuf(n int) []int32 {
	bp := intBufPool.Get().(*[]int32)
	buf := *bp
	if cap(buf) < n {
		buf = make([]int32, n)
		*bp = buf
	}
	return buf[:n]
}

// putIntBuf returns a buffer to the pool.
func putIntBuf(buf []int32) {
	if poolPoison {
		for i, b := 0, buf[:cap(buf)]; i < len(b); i++ {
			b[i] = -0x5A5A5A5B
		}
	}
	bp := &buf
	intBufPool.Put(bp)
}

// getFloatBuf returns a buffer of at least size n from the pool.
func getFloatBuf(n int) []float64 {
	bp := floatBufPool.Get().(*[]float64)
	buf := *bp
	if cap(buf) < n {
		buf = make([]float64, n)
		*bp = buf
	}
	return buf[:n]
}

// Forward53 performs the forward 5-3 reversible wavelet transform.
// The input slice is modified in-place.
// length is the number of samples to transform.
// After transformation:
// - Even indices contain low-pass (L) coefficients
// - Odd indices contain high-pass (H) coefficients
func Forward53(data []int32, length int) {
	if length < 2 {
		return
	}

	// Apply lifting steps with loop unrolling
	// Step 1: Update odd samples (high-pass)
	// H[n] = X[2n+1] - floor((X[2n] + X[2n+2]) / 2)
	i := 1
	// Unroll by 4 (processes indices 1, 3, 5, 7)
	for ; i+6 < length-1; i += 8 {
		data[i] -= (data[i-1] + data[i+1]) >> 1
		data[i+2] -= (data[i+1] + data[i+3]) >> 1
		data[i+4] -= (data[i+3] + data[i+5]) >> 1
		data[i+6] -= (data[i+5] + data[i+7]) >> 1
	}
	for ; i < length-1; i += 2 {
		data[i] -= (data[i-1] + data[i+1]) >> 1
	}
	// Handle last odd sample (symmetric extension)
	if length&1 == 0 {
		data[length-1] -= data[length-2]
	}

	// Step 2: Update even samples (low-pass)
	// L[n] = X[2n] + floor((H[n-1] + H[n] + 2) / 4)
	data[0] += (data[1] + data[1] + 2) >> 2
	i = 2
	// Unroll by 4 (processes indices 2, 4, 6, 8)
	for ; i+6 < length-1; i += 8 {
		data[i] += (data[i-1] + data[i+1] + 2) >> 2
		data[i+2] += (data[i+1] + data[i+3] + 2) >> 2
		data[i+4] += (data[i+3] + data[i+5] + 2) >> 2
		data[i+6] += (data[i+5] + data[i+7] + 2) >> 2
	}
	for ; i < length-1; i += 2 {
		data[i] += (data[i-1] + data[i+1] + 2) >> 2
	}
	// Handle last even sample
	if length&1 != 0 {
		data[length-1] += (data[length-2] + data[length-2] + 2) >> 2
	}

	// Rearrange coefficients: L L L... H H H...
	deinterleave(data, length)
}

// Inverse53 performs the inverse 5-3 reversible wavelet transform.
// Reconstructs the original signal from wavelet coefficients.
func Inverse53(data []int32, length int) {
	if length < 2 {
		return
	}

	// Rearrange from L L L... H H H... to interleaved
	interleave(data, length)

	// Reverse lifting steps
	// Step 1: Undo low-pass update
	data[0] -= (data[1] + data[1] + 2) >> 2
	for i := 2; i < length-1; i += 2 {
		data[i] -= (data[i-1] + data[i+1] + 2) >> 2
	}
	if length&1 != 0 {
		data[length-1] -= (data[length-2] + data[length-2] + 2) >> 2
	}

	// Step 2: Undo high-pass update
	for i := 1; i < length-1; i += 2 {
		data[i] += (data[i-1] + data[i+1]) >> 1
	}
	if length&1 == 0 {
		data[length-1] += data[length-2]
	}
}

// The 9-7 arithmetic here and in tile.go is the same on every platform. The Go
// specification lets a compiler round x*y+z once instead of twice, and says
// an explicit conversion prevents it, so every product is converted to float64
// before anything is added to it. Leaving one out changes nothing on amd64,
// whose compiler does not fuse by default, and the low bits on arm64
// (TestIrreversibleTransformsAreTheSameOnEveryPlatform).

// 9-7 filter coefficients (from ITU-T Rec. T.800)
const (
	alpha97 = -1.586134342059924 // Step 1
	beta97  = -0.052980118572961 // Step 2
	gamma97 = 0.882911075530934  // Step 3
	delta97 = 0.443506852043971  // Step 4
	k97     = 1.230174104914001  // Scaling factor
	k97Inv  = 0.812893066115961  // 1/k
)

// Forward97 performs the forward 9-7 irreversible wavelet transform.
// Uses floating-point arithmetic for lossy compression.
func Forward97(data []float64, length int) {
	if length < 2 {
		return
	}

	// Step 1: Predict (alpha)
	for i := 1; i < length-1; i += 2 {
		data[i] += float64(alpha97 * (data[i-1] + data[i+1]))
	}
	if length&1 == 0 {
		data[length-1] += float64(2 * alpha97 * data[length-2])
	}

	// Step 2: Update (beta)
	data[0] += float64(2 * beta97 * data[1])
	for i := 2; i < length-1; i += 2 {
		data[i] += float64(beta97 * (data[i-1] + data[i+1]))
	}
	if length&1 != 0 {
		data[length-1] += float64(2 * beta97 * data[length-2])
	}

	// Step 3: Predict (gamma)
	for i := 1; i < length-1; i += 2 {
		data[i] += float64(gamma97 * (data[i-1] + data[i+1]))
	}
	if length&1 == 0 {
		data[length-1] += float64(2 * gamma97 * data[length-2])
	}

	// Step 4: Update (delta)
	data[0] += float64(2 * delta97 * data[1])
	for i := 2; i < length-1; i += 2 {
		data[i] += float64(delta97 * (data[i-1] + data[i+1]))
	}
	if length&1 != 0 {
		data[length-1] += float64(2 * delta97 * data[length-2])
	}

	// Step 5: Scale
	for i := 0; i < length; i += 2 {
		data[i] = float64(data[i] * k97Inv)
	}
	for i := 1; i < length; i += 2 {
		data[i] = float64(data[i] * k97)
	}

	// Rearrange coefficients
	deinterleaveFloat(data, length)
}

// Inverse97 performs the inverse 9-7 irreversible wavelet transform.
func Inverse97(data []float64, length int) {
	if length < 2 {
		return
	}

	// Rearrange from separated to interleaved
	interleaveFloat(data, length)

	// Undo scaling
	for i := 0; i < length; i += 2 {
		data[i] = float64(data[i] * k97)
	}
	for i := 1; i < length; i += 2 {
		data[i] = float64(data[i] * k97Inv)
	}

	// Undo Step 4: Update (delta)
	data[0] -= float64(2 * delta97 * data[1])
	for i := 2; i < length-1; i += 2 {
		data[i] -= float64(delta97 * (data[i-1] + data[i+1]))
	}
	if length&1 != 0 {
		data[length-1] -= float64(2 * delta97 * data[length-2])
	}

	// Undo Step 3: Predict (gamma)
	for i := 1; i < length-1; i += 2 {
		data[i] -= float64(gamma97 * (data[i-1] + data[i+1]))
	}
	if length&1 == 0 {
		data[length-1] -= float64(2 * gamma97 * data[length-2])
	}

	// Undo Step 2: Update (beta)
	data[0] -= float64(2 * beta97 * data[1])
	for i := 2; i < length-1; i += 2 {
		data[i] -= float64(beta97 * (data[i-1] + data[i+1]))
	}
	if length&1 != 0 {
		data[length-1] -= float64(2 * beta97 * data[length-2])
	}

	// Undo Step 1: Predict (alpha)
	for i := 1; i < length-1; i += 2 {
		data[i] -= float64(alpha97 * (data[i-1] + data[i+1]))
	}
	if length&1 == 0 {
		data[length-1] -= float64(2 * alpha97 * data[length-2])
	}
}

// deinterleave rearranges data from interleaved to separated (L...H...).
func deinterleave(data []int32, length int) {
	if length < 2 {
		return
	}

	temp := getIntBuf(length)
	halfLen := (length + 1) / 2

	// Copy even samples (low-pass) to first half
	for i, j := 0, 0; i < length; i, j = i+2, j+1 {
		temp[j] = data[i]
	}
	// Copy odd samples (high-pass) to second half
	for i, j := 1, halfLen; i < length; i, j = i+2, j+1 {
		temp[j] = data[i]
	}

	copy(data[:length], temp[:length])
	putIntBuf(temp)
}

// interleave rearranges data from separated (L...H...) to interleaved.
func interleave(data []int32, length int) {
	if length < 2 {
		return
	}

	temp := getIntBuf(length)
	copy(temp[:length], data[:length])

	halfLen := (length + 1) / 2

	// Copy low-pass samples to even positions
	for i, j := 0, 0; j < halfLen; i, j = i+2, j+1 {
		data[i] = temp[j]
	}
	// Copy high-pass samples to odd positions
	for i, j := 1, halfLen; j < length; i, j = i+2, j+1 {
		data[i] = temp[j]
	}
	putIntBuf(temp)
}

// deinterleaveFloat rearranges float64 data from interleaved to separated.
func deinterleaveFloat(data []float64, length int) {
	if length < 2 {
		return
	}

	temp := getFloatBuf(length)
	halfLen := (length + 1) / 2

	for i, j := 0, 0; i < length; i, j = i+2, j+1 {
		temp[j] = data[i]
	}
	for i, j := 1, halfLen; i < length; i, j = i+2, j+1 {
		temp[j] = data[i]
	}

	copy(data[:length], temp[:length])
	putFloatBuf(temp)
}

// interleaveFloat rearranges float64 data from separated to interleaved.
func interleaveFloat(data []float64, length int) {
	if length < 2 {
		return
	}

	temp := getFloatBuf(length)
	copy(temp[:length], data[:length])

	halfLen := (length + 1) / 2

	for i, j := 0, 0; j < halfLen; i, j = i+2, j+1 {
		data[i] = temp[j]
	}
	for i, j := 1, halfLen; j < length; i, j = i+2, j+1 {
		data[i] = temp[j]
	}
	putFloatBuf(temp)
}

// putFloatBuf returns a buffer to the pool.
func putFloatBuf(buf []float64) {
	if poolPoison {
		for i, b := 0, buf[:cap(buf)]; i < len(b); i++ {
			b[i] = -1.5e300
		}
	}
	bp := &buf
	floatBufPool.Put(bp)
}

// forward2D53Stride transforms the top-left width x height sub-rectangle of a
// row-major array whose rows are stride samples apart. Multi-level
// decomposition needs this: the LL subband of level N is a sub-rectangle of
// the full-width array, not a compact width-wide array of its own.
// The vertical pass runs first. ISO/IEC 15444-1 defines the inverse 2D_SR
// (F.3.8.1) as 2D_INTERLEAVE, then HOR_SR, then VER_SR, so the forward 2D_SD
// must be the exact reverse: VER_SD, then HOR_SD. The 5/3 lifting steps floor
// their intermediates, so the two orders are not interchangeable - they differ
// by one LSB on many coefficients, and a decoder that undoes them in the wrong
// order still reproduces its own encoder's input exactly while agreeing with
// no other implementation.
func forward2D53Stride(data []int32, stride, width, height int) {
	// Transform columns using pooled buffer
	// Process 4 columns at a time for better cache utilization
	col := getIntBuf(height * 4)
	x := 0
	for ; x+4 <= width; x += 4 {
		// Extract 4 columns
		for yy := 0; yy < height; yy++ {
			rowStart := yy * stride
			col[yy] = data[rowStart+x]
			col[height+yy] = data[rowStart+x+1]
			col[2*height+yy] = data[rowStart+x+2]
			col[3*height+yy] = data[rowStart+x+3]
		}
		// Transform all 4
		Forward53(col[:height], height)
		Forward53(col[height:2*height], height)
		Forward53(col[2*height:3*height], height)
		Forward53(col[3*height:4*height], height)
		// Write back
		for yy := 0; yy < height; yy++ {
			rowStart := yy * stride
			data[rowStart+x] = col[yy]
			data[rowStart+x+1] = col[height+yy]
			data[rowStart+x+2] = col[2*height+yy]
			data[rowStart+x+3] = col[3*height+yy]
		}
	}
	// Handle remaining columns
	for ; x < width; x++ {
		for yy := 0; yy < height; yy++ {
			col[yy] = data[yy*stride+x]
		}
		Forward53(col[:height], height)
		for yy := 0; yy < height; yy++ {
			data[yy*stride+x] = col[yy]
		}
	}
	putIntBuf(col)

	// Transform rows - unroll by 4 for better pipelining
	y := 0
	for ; y+4 <= height; y += 4 {
		Forward53(data[y*stride:y*stride+width], width)
		Forward53(data[(y+1)*stride:(y+1)*stride+width], width)
		Forward53(data[(y+2)*stride:(y+2)*stride+width], width)
		Forward53(data[(y+3)*stride:(y+3)*stride+width], width)
	}
	for ; y < height; y++ {
		Forward53(data[y*stride:y*stride+width], width)
	}
}

// inverse2D53Stride is the inverse of forward2D53Stride: one level of the 2D
// inverse 5-3 transform over a sub-rectangle with an explicit stride.
// Rows first, then columns: 2D_SR in ISO/IEC 15444-1 F.3.8.1 is HOR_SR followed
// by VER_SR, the reverse of the forward pass order.
func inverse2D53Stride(data []int32, stride, width, height int) {
	// Transform rows
	for y := 0; y < height; y++ {
		Inverse53(data[y*stride:y*stride+width], width)
	}

	// Transform columns
	col := getIntBuf(height)
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			col[y] = data[y*stride+x]
		}
		Inverse53(col, height)
		for y := 0; y < height; y++ {
			data[y*stride+x] = col[y]
		}
	}
	putIntBuf(col)
}

// Share runs f over 0 to n in one or more ranges that cover it, and returns
// when every range is done. The 2D forward 9-7 takes one, because the rows
// of a level do not depend on each other and nor do its columns.
type Share func(n int, f func(from, to int))

// alone is the Share that keeps the work where it is.
func alone(n int, f func(from, to int)) { f(0, n) }

// forward2D97Stride is one level of the 2D forward 9-7 transform over a
// sub-rectangle with an explicit stride.
// Columns first, then rows: ISO/IEC 15444-1 F.4.8 orders the forward 2D pass
// VER_SD before HOR_SD.
func forward2D97Stride(data []float64, stride, width, height int, share Share) {
	// Transform columns
	share(width, func(from, to int) { forward97Columns(data, stride, height, from, to) })

	// Transform rows
	share(height, func(from, to int) {
		for y := from; y < to; y++ {
			Forward97(data[y*stride:y*stride+width], width)
		}
	})
}

// inverse2D97Stride is one level of the 2D inverse 9-7 transform over a
// sub-rectangle with an explicit stride.
// Rows first, then columns: ISO/IEC 15444-1 F.3.8.1 orders the inverse 2D pass
// HOR_SR before VER_SR.
func inverse2D97Stride(data []float64, stride, width, height int) {
	// Transform rows
	for y := 0; y < height; y++ {
		Inverse97(data[y*stride:y*stride+width], width)
	}

	// Transform columns using pooled buffer
	col := getFloatBuf(height)
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			col[y] = data[y*stride+x]
		}
		Inverse97(col, height)
		for y := 0; y < height; y++ {
			data[y*stride+x] = col[y]
		}
	}
	putFloatBuf(col)
}

// columnBatch is how many columns are transformed together. The samples of a
// column lie a row apart in memory, so one at a time costs a cache line for
// every sample.
const columnBatch = 8

// forward97Columns is Forward97 of columns from to to-1, to the last bit
// (TestColumnBatchesMatchSingleLines).
func forward97Columns(data []float64, stride, height, from, to int) {
	if height < 2 {
		return
	}
	buf := getFloatBuf(height * columnBatch)
	low := (height + 1) / 2
	for x := from; x < to; x += columnBatch {
		n := min(columnBatch, to-x)
		for y := 0; y < height; y++ {
			copy(buf[y*columnBatch:], data[y*stride+x:y*stride+x+n])
		}
		liftRows(buf, height, n, 1, alpha97)
		liftRows(buf, height, n, 0, beta97)
		liftRows(buf, height, n, 1, gamma97)
		liftRows(buf, height, n, 0, delta97)
		for y := 0; y < height; y++ {
			row, scale := y/2, k97Inv
			if y&1 != 0 {
				row, scale = low+y/2, k97
			}
			scaleRow(data[row*stride+x:row*stride+x+n], buf[y*columnBatch:y*columnBatch+n], scale)
		}
	}
	putFloatBuf(buf)
}

// scaleRow sets each sample of out to scale times that of in.
func scaleRow(out, in []float64, scale float64) {
	in = in[:len(out)]
	for i := range out {
		out[i] = float64(in[i] * scale)
	}
}

// liftRows is one lifting step down n columns, held columnBatch to a row in
// buf: it adds c times the sum of the rows above and below to every other row,
// from first on. The row past either end is the one inside it, as period
// symmetric extension has it.
func liftRows(buf []float64, height, n, first int, c float64) {
	for y := first; y < height; y += 2 {
		above, below := y-1, y+1
		if above < 0 {
			above = below
		}
		if below == height {
			below = y - 1
		}
		row := buf[y*columnBatch : y*columnBatch+n]
		a, b := buf[above*columnBatch:][:len(row)], buf[below*columnBatch:][:len(row)]
		for i := range row {
			row[i] += float64(c * (a[i] + b[i]))
		}
	}
}

// Forward53_32bit performs the forward 5-3 reversible wavelet transform
// with overflow-safe 64-bit intermediate arithmetic for 32-bit data.
func Forward53_32bit(data []int32, length int) {
	if length < 2 {
		return
	}

	// Step 1: Update odd samples (high-pass) using int64 intermediates
	for i := 1; i < length-1; i += 2 {
		data[i] -= int32((int64(data[i-1]) + int64(data[i+1])) >> 1)
	}
	if length&1 == 0 {
		data[length-1] -= data[length-2]
	}

	// Step 2: Update even samples (low-pass) using int64 intermediates
	data[0] += int32((int64(data[1]) + int64(data[1]) + 2) >> 2)
	for i := 2; i < length-1; i += 2 {
		data[i] += int32((int64(data[i-1]) + int64(data[i+1]) + 2) >> 2)
	}
	if length&1 != 0 {
		data[length-1] += int32((int64(data[length-2]) + int64(data[length-2]) + 2) >> 2)
	}

	deinterleave(data, length)
}

// Inverse53_32bit performs the inverse 5-3 reversible wavelet transform
// with overflow-safe 64-bit intermediate arithmetic for 32-bit data.
func Inverse53_32bit(data []int32, length int) {
	if length < 2 {
		return
	}

	interleave(data, length)

	// Step 1: Undo low-pass update
	data[0] -= int32((int64(data[1]) + int64(data[1]) + 2) >> 2)
	for i := 2; i < length-1; i += 2 {
		data[i] -= int32((int64(data[i-1]) + int64(data[i+1]) + 2) >> 2)
	}
	if length&1 != 0 {
		data[length-1] -= int32((int64(data[length-2]) + int64(data[length-2]) + 2) >> 2)
	}

	// Step 2: Undo high-pass update
	for i := 1; i < length-1; i += 2 {
		data[i] += int32((int64(data[i-1]) + int64(data[i+1])) >> 1)
	}
	if length&1 == 0 {
		data[length-1] += data[length-2]
	}
}

// forward2D53Stride32bit is forward2D53Stride with arithmetic that cannot
// overflow on 32-bit data.
// Columns first, then rows, matching forward2D53Stride and ISO/IEC 15444-1
// F.4.8 (VER_SD before HOR_SD).
func forward2D53Stride32bit(data []int32, stride, width, height int) {
	// Transform columns
	col := getIntBuf(height)
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			col[y] = data[y*stride+x]
		}
		Forward53_32bit(col[:height], height)
		for y := 0; y < height; y++ {
			data[y*stride+x] = col[y]
		}
	}
	putIntBuf(col)

	// Transform rows
	for y := 0; y < height; y++ {
		Forward53_32bit(data[y*stride:y*stride+width], width)
	}
}

// inverse2D53Stride32bit is inverse2D53Stride with arithmetic that cannot
// overflow on 32-bit data.
// Rows first, then columns, matching inverse2D53Stride and ISO/IEC 15444-1
// F.3.8.1 (HOR_SR before VER_SR).
func inverse2D53Stride32bit(data []int32, stride, width, height int) {
	// Transform rows
	for y := 0; y < height; y++ {
		Inverse53_32bit(data[y*stride:y*stride+width], width)
	}

	// Transform columns
	col := getIntBuf(height)
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			col[y] = data[y*stride+x]
		}
		Inverse53_32bit(col[:height], height)
		for y := 0; y < height; y++ {
			data[y*stride+x] = col[y]
		}
	}
	putIntBuf(col)
}

// DecomposeMultiLevel53_32bit performs multi-level 2D wavelet decomposition
// with overflow-safe arithmetic for 32-bit data.
func DecomposeMultiLevel53_32bit(data []int32, width, height, levels int) {
	w, h := width, height
	for level := 0; level < levels; level++ {
		forward2D53Stride32bit(data, width, w, h)
		w = (w + 1) / 2
		h = (h + 1) / 2
	}
}

// ReconstructMultiLevel53_32bit performs multi-level 2D wavelet reconstruction
// with overflow-safe arithmetic for 32-bit data.
func ReconstructMultiLevel53_32bit(data []int32, width, height, levels int) {
	dims := make([]struct{ w, h int }, levels)
	w, h := width, height
	for level := 0; level < levels; level++ {
		dims[level] = struct{ w, h int }{w, h}
		w = (w + 1) / 2
		h = (h + 1) / 2
	}

	for level := levels - 1; level >= 0; level-- {
		inverse2D53Stride32bit(data, width, dims[level].w, dims[level].h)
	}
}

// DecomposeMultiLevel53 performs multi-level 2D 5/3 wavelet decomposition in-place.
func DecomposeMultiLevel53(data []int32, width, height, levels int) {
	w, h := width, height
	for level := 0; level < levels; level++ {
		forward2D53Stride(data, width, w, h)
		w = (w + 1) / 2
		h = (h + 1) / 2
	}
}

// ReconstructMultiLevel performs multi-level 2D wavelet reconstruction.
func ReconstructMultiLevel53(data []int32, width, height, levels int) {
	// Calculate dimensions at coarsest level
	dims := make([]struct{ w, h int }, levels)
	w, h := width, height
	for level := 0; level < levels; level++ {
		dims[level] = struct{ w, h int }{w, h}
		w = (w + 1) / 2
		h = (h + 1) / 2
	}

	// Reconstruct from coarsest to finest
	for level := levels - 1; level >= 0; level-- {
		inverse2D53Stride(data, width, dims[level].w, dims[level].h)
	}
}

// shareOf is the caller's Share, or alone if it gave none.
func shareOf(share []Share) Share {
	if len(share) == 0 {
		return alone
	}
	return share[0]
}

// DecomposeMultiLevel97 performs multi-level 2D 9-7 wavelet decomposition,
// with the work divided by share if one is given. What it returns does not
// depend on how.
func DecomposeMultiLevel97(data []float64, width, height, levels int, share ...Share) {
	w, h := width, height
	for level := 0; level < levels; level++ {
		forward2D97Stride(data, width, w, h, shareOf(share))
		w = (w + 1) / 2
		h = (h + 1) / 2
	}
}

// ReconstructMultiLevel97 performs multi-level 2D 9-7 wavelet reconstruction.
func ReconstructMultiLevel97(data []float64, width, height, levels int) {
	dims := make([]struct{ w, h int }, levels)
	w, h := width, height
	for level := 0; level < levels; level++ {
		dims[level] = struct{ w, h int }{w, h}
		w = (w + 1) / 2
		h = (h + 1) / 2
	}

	for level := levels - 1; level >= 0; level-- {
		inverse2D97Stride(data, width, dims[level].w, dims[level].h)
	}
}
