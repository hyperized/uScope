package canvas

import (
	"image"
	"image/color"
	"slices"
)

// ClearRows paints the whole canvas one colour per row: the first row takes
// rows[0], the next rows[1], and every row past the end of rows takes rest.
// Entries past the bottom of the canvas are ignored, so a caller can hand
// over a gradient measured against a picture taller than the canvas.
//
// It is Clear for a picture whose background changes down the frame, such as
// a sky, and it costs the same: each row is written once, by doubling copies
// along it, and the rows that share rest are one row copied down. Painting a
// gradient over a cleared frame instead would write every pixel of it twice.
//
// rows is only read, never kept, so the caller may reuse it.
func (c *Canvas) ClearRows(rows []color.RGBA, rest color.RGBA) {
	c.ClearRowsExcept(rows, rest, nil)
}

// ClearRowsExcept is ClearRows that leaves alone every row whose entry in
// skip is true, counted from the canvas's first row like rows. Rows past the
// end of skip are cleared. On a canvas from Band both are counted from the
// parent's first row, so the slices that clear a whole picture clear each
// band of it the same way.
//
// It is for a picture something opaque is about to cover edge to edge on
// some rows, such as the ground under a sky: clearing those rows only to
// paint over every pixel of them was a whole write of the frame's lower half
// thrown away. CoveredRows says which rows a fill will cover.
func (c *Canvas) ClearRowsExcept(rows []color.RGBA, rest color.RGBA, skip []bool) {
	if r := c.link.rec; r != nil {
		r.clearRows(c, rows, rest, skip)

		return
	}

	rect := c.img.Rect
	width := rect.Dx() * bytesPerPixel
	painted := -1

	//nolint:varnamelen // y is the pixel-addressing idiom used throughout this package.
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		index := y - c.frame.Min.Y
		if index < len(skip) && skip[index] {
			continue
		}

		if index < len(rows) {
			c.hline(rect.Min.X, rect.Max.X-1, y, rows[index])

			continue
		}

		// The rows that share rest are one row painted and then copied
		// down, which is cheaper than doubling copies along each of them.
		off := c.img.PixOffset(rect.Min.X, y)
		if painted < 0 {
			c.hline(rect.Min.X, rect.Max.X-1, y, rest)

			painted = off

			continue
		}

		copy(c.img.Pix[off:off+width], c.img.Pix[painted:painted+width])
	}
}

// CoveredRows marks, for each row of the canvas, whether FillPolygon of rings
// clipped to clip would paint every pixel of clip on that row, and returns
// the marks, one per row from the canvas's first, in dst grown as needed.
// On a canvas from Band the marks run from the parent's first row, as
// ClearRowsExcept reads them, and only the band's own rows can be marked.
//
// It runs the fill's own sweep without painting, so its answer is the fill's
// to the pixel: a row it marks is one the fill, or any FillLayersZoned whose
// lowest layer is these rings, writes edge to edge. That is what makes it
// safe to skip clearing a row it marks before such a fill.
func (c *Canvas) CoveredRows(rings [][]image.Point, clip image.Rectangle, dst []bool) []bool {
	dst = slices.Grow(dst[:0], c.frame.Dy())[:c.frame.Dy()]
	clear(dst)

	area := clip.Intersect(c.img.Rect)
	if area.Empty() {
		return dst
	}

	c.edges = buildEdges(c.edges[:0], rings, clip.Intersect(c.frame), area)
	if len(c.edges) == 0 {
		return dst
	}

	c.edges, c.spare = sortByTop(c.edges, c.spare, &c.tops)
	c.active = c.active[:0]
	next := 0

	//nolint:varnamelen // y is the pixel-addressing idiom used throughout this package.
	for y := c.edges[0].top; y < area.Max.Y; y++ {
		c.active = retire(c.active, y)
		c.active, next = admit(c.active, c.edges, next, y)

		dst[y-c.frame.Min.Y] = c.rowCovered(area)

		advance(c.active)
	}

	return dst
}

// rowCovered reports whether the active edges' even-odd spans on the current
// row take in the whole width of area, by fillRow's own pairing. Spans that
// meet end to end, as two rings side by side give, cover the join between
// them.
func (c *Canvas) rowCovered(area image.Rectangle) bool {
	c.sortCrossings()

	reach := area.Min.X

	for index := 0; index+1 < len(c.crossings) && reach < area.Max.X; index += 2 {
		if pixelAt(c.crossings[index]) > reach {
			return false
		}

		reach = max(reach, pixelAt(c.crossings[index+1]))
	}

	return reach >= area.Max.X
}

// RowPainter paints rows of a picture itself, for work no primitive here
// covers, such as compositing a buffer of its own over the frame.
//
// PaintRows paints the rows from top up to bottom of dst, which are always
// inside dst.Rect, across dst.Rect's columns. The contract is what lets the
// rows be split between goroutines:
//
//   - It reads and writes no pixel outside those rows, and nothing outside
//     dst.Rect's columns.
//   - A row comes out the same however the range it belongs to was cut, so
//     painting rows 0 to 10 and then 10 to 20 gives what 0 to 20 gives.
//   - It may be called for different ranges at once, from different
//     goroutines, and must be safe for that.
//   - It does not call back into the canvas.
type RowPainter interface {
	PaintRows(dst *image.RGBA, top, bottom int)
}

// PaintRows has painter paint the canvas's rows from top up to bottom,
// clipped to the canvas. Nothing is called when no row is left.
//
// With a recorder attached the call is recorded like any primitive and the
// painter runs at the next replay, a band at a time, possibly on several
// goroutines at once. Whatever it reads must stay as it is until that
// replay has finished, and the painter itself is kept until then. A barrier
// and End return with it finished; after a Handoff it is still running, and
// only the next barrier or End says it is done. Pass a pointer: converting
// a value type to the interface allocates.
func (c *Canvas) PaintRows(painter RowPainter, top, bottom int) {
	if r := c.link.rec; r != nil {
		r.paintRows(c, painter, top, bottom)

		return
	}

	top, bottom = max(top, c.img.Rect.Min.Y), min(bottom, c.img.Rect.Max.Y)
	if top < bottom {
		painter.PaintRows(c.img, top, bottom)
	}
}
