package canvas

import (
	"image"
	"image/color"
	"math"
)

// op names a recorded primitive. Each one has a record method on Recorder,
// which writes its body after the header open wrote, and an entry in
// replayers, which reads the body back and calls the primitive on a band.
type op uint8

const (
	opSet op = iota
	opBlend
	opClear
	opFillRect
	opBlendRect
	opRect
	opStrokeRect
	opLine
	opStrokeLine
	opLineAA
	opStrokeLineAA
	opBlendLineAA
	opCircle
	opFillCircle
	opBlendCircle
	opStrokeCircle
	opBlendStrokeCircle
	opDashedCircle
	opStrokeDashedCircle
	opFillTriangle
	opFillPolygon
	opBlendPolygon
	opBlendQuad
	opBlendQuadWide
	opLayers
	opClearRows
	opPaintRows
	opCount
)

// replayer paints one recorded command on a band. body is the command's
// words after its header, and from the page it was recorded in, which is
// where its arena offsets point. A replayer takes the page rather than the
// Recorder because the Recorder's own arenas are the page being written,
// which is another one whenever a handed-off page is replayed.
type replayer func(from *page, worker *bandWorker, body []uint64, col color.RGBA)

// replayTable is the replayer for every op, indexed by op. It is built by a
// function, once per Recorder, rather than held in a package variable: the
// replayers call the primitives, which record, which can replay, and Go
// refuses a package variable whose initialiser reaches itself that way.
func replayTable() [opCount]replayer {
	return [opCount]replayer{
		opSet: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			x, y := wordPair(body[0])
			worker.canv.Set(x, y, col)
		},
		opBlend: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			x, y := wordPair(body[0])
			worker.canv.Blend(x, y, col, wordFloat(body[1]))
		},
		opClear: func(_ *page, worker *bandWorker, _ []uint64, col color.RGBA) { worker.canv.Clear(col) },
		opFillRect: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.FillRect(wordRect(body), col)
		},
		opBlendRect: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.BlendRect(wordRect(body), col, wordFloat(body[2]))
		},
		opRect: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.Rect(intRect(body), col)
		},
		opStrokeRect: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.StrokeRect(intRect(body), wordInt(body[4]), col)
		},
		opLine: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.Line(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), wordInt(body[3]), col)
		},
		opStrokeLine: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.StrokeLine(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), wordInt(body[3]),
				wordInt(body[4]), col)
		},
		opLineAA: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.LineAA(wordFloat(body[0]), wordFloat(body[1]), wordFloat(body[2]), wordFloat(body[3]), col)
		},
		opStrokeLineAA: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.StrokeLineAA(wordFloat(body[0]), wordFloat(body[1]), wordFloat(body[2]), wordFloat(body[3]),
				wordInt(body[4]), col)
		},
		opBlendLineAA: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.BlendLineAA(wordFloat(body[0]), wordFloat(body[1]), wordFloat(body[2]), wordFloat(body[3]),
				wordInt(body[4]), col, wordFloat(body[5]))
		},
		opCircle: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.Circle(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), col)
		},
		opFillCircle: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.FillCircle(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), col)
		},
		opBlendCircle: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.BlendCircle(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), col, wordFloat(body[3]))
		},
		opStrokeCircle: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.StrokeCircle(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), wordInt(body[3]), col)
		},
		opBlendStrokeCircle: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.BlendStrokeCircle(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), wordInt(body[3]), col,
				wordFloat(body[4]))
		},
		opDashedCircle: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.DashedCircle(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), wordInt(body[3]),
				wordInt(body[4]), col)
		},
		opStrokeDashedCircle: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.StrokeDashedCircle(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), wordInt(body[3]),
				wordInt(body[4]), wordInt(body[5]), col)
		},
		opFillTriangle: func(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.canv.FillTriangle(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), wordInt(body[3]),
				wordInt(body[4]), wordInt(body[5]), col)
		},
		opFillPolygon: func(from *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.rings, _, _ = from.ringHeads(worker.rings[:0], wordInt(body[2]), wordInt(body[3]), wordInt(body[4]))
			worker.canv.FillPolygon(worker.rings, wordRect(body), col)
		},
		opBlendPolygon: func(from *page, worker *bandWorker, body []uint64, col color.RGBA) {
			worker.rings, _, _ = from.ringHeads(worker.rings[:0], wordInt(body[2]), wordInt(body[3]), wordInt(body[4]))
			worker.canv.BlendPolygon(worker.rings, wordRect(body), col, wordFloat(body[5]))
		},
		opBlendQuad:     replayQuad,
		opBlendQuadWide: replayQuadWide,
		opLayers: func(from *page, worker *bandWorker, body []uint64, _ color.RGBA) {
			from.replayLayers(worker, body)
		},
		opClearRows: func(from *page, worker *bandWorker, body []uint64, col color.RGBA) {
			rows, skip := wordInt(body[0]), wordInt(body[2])
			inks, flags := from.inks[rows:rows+wordInt(body[1])], from.flags[skip:skip+wordInt(body[3])]
			worker.canv.ClearRowsExcept(inks, col, flags)
		},
		opPaintRows: func(from *page, worker *bandWorker, body []uint64, _ color.RGBA) {
			worker.canv.PaintRows(from.painters[wordInt(body[0])], wordInt(body[1]), wordInt(body[2]))
		},
	}
}

// replayQuad is opBlendQuad's replayer: the clip, the alpha, then the four
// corners a word each.
func replayQuad(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
	var quad [quadEdges]image.Point
	for index := range quad {
		quad[index].X, quad[index].Y = wordPair(body[3+index])
	}

	worker.canv.BlendQuad(quad, wordRect(body), col, wordFloat(body[2]))
}

// replayQuadWide is replayQuad with each corner in two whole words.
func replayQuadWide(_ *page, worker *bandWorker, body []uint64, col color.RGBA) {
	var quad [quadEdges]image.Point
	for index := range quad {
		quad[index] = image.Pt(wordInt(body[3+2*index]), wordInt(body[4+2*index]))
	}

	worker.canv.BlendQuad(quad, wordRect(body), col, wordFloat(body[2]))
}

// intRect reads a rectangle stored as four whole ints.
func intRect(body []uint64) image.Rectangle {
	return image.Rect(wordInt(body[0]), wordInt(body[1]), wordInt(body[2]), wordInt(body[3]))
}

// rowsOf is the rows from top up to bottom, clamped so a coordinate far off
// the picture cannot overflow an int on the way.
func rowsOf(top, bottom float64) (int, int) {
	const far = 1 << 40

	return int(math.Max(top, -far)), int(math.Min(bottom, far))
}

// lineRows is the rows an anti-aliased line between y0 and y1, band pixels
// thick, can touch: its own rows, the band, and two more for the rounding of
// the ends to whole columns.
func lineRows(y0, y1, band float64) (int, int) {
	return rowsOf(math.Floor(min(y0, y1))-band-2, math.Ceil(max(y0, y1))+band+3)
}

// circleRows is the rows a ring or disc of radius around row y can touch,
// with width for a thick ring.
func circleRows(y, radius, width int) (int, int) {
	reach := max(radius, 0) + max(width, 1) + 1

	return y - reach, y + reach + 1
}

func (r *Recorder) set(canv *Canvas, x, y int, col color.RGBA) {
	if image.Pt(x, y).In(canv.img.Rect) && r.open(canv, opSet, col, y, y+1) {
		r.words = append(r.words, pairWord(x, y))
	}
}

func (r *Recorder) blend(canv *Canvas, x, y int, col color.RGBA, alpha float64) {
	if image.Pt(x, y).In(canv.img.Rect) && r.open(canv, opBlend, col, y, y+1) {
		r.words = append(r.words, pairWord(x, y), floatWord(alpha))
	}
}

func (r *Recorder) clear(canv *Canvas, col color.RGBA) {
	r.open(canv, opClear, col, canv.img.Rect.Min.Y, canv.img.Rect.Max.Y)
}

// fillRect records FillRect and BlendRect, which paint nothing outside the
// canvas and so can be stored clipped to it.
func (r *Recorder) fillRect(canv *Canvas, kind op, rect image.Rectangle, col color.RGBA, alpha float64) {
	area := rect.Intersect(canv.img.Rect)
	if area.Empty() || !r.open(canv, kind, col, area.Min.Y, area.Max.Y) {
		return
	}

	r.rectWords(area)

	if kind == opBlendRect {
		r.words = append(r.words, floatWord(alpha))
	}
}

// outline records Rect and StrokeRect, whose edges depend on the rectangle
// as given and so are stored whole.
func (r *Recorder) outline(canv *Canvas, kind op, rect image.Rectangle, width int, col color.RGBA) {
	if !r.open(canv, kind, col, rect.Min.Y, rect.Max.Y) {
		return
	}

	r.words = append(r.words, intWord(rect.Min.X), intWord(rect.Min.Y), intWord(rect.Max.X), intWord(rect.Max.Y))

	if kind == opStrokeRect {
		r.words = append(r.words, intWord(width))
	}
}

//nolint:varnamelen // x0, y0, x1, y1 is how Line spells them.
func (r *Recorder) line(canv *Canvas, kind op, x0, y0, x1, y1, width int, col color.RGBA) {
	if !r.open(canv, kind, col, min(y0, y1), max(y0, y1)+max(width, 1)) {
		return
	}

	r.words = append(r.words, intWord(x0), intWord(y0), intWord(x1), intWord(y1))

	if kind == opStrokeLine {
		r.words = append(r.words, intWord(width))
	}
}

// lineAA records the three anti-aliased lines. All three draw nothing for a
// coordinate that is not a finite number, so nothing is recorded for one.
func (r *Recorder) lineAA(canv *Canvas, kind op, ends [4]float64, width int, col color.RGBA, alpha float64) {
	for _, end := range ends {
		if invalidCoordinate(end) {
			return
		}
	}

	top, bottom := lineRows(ends[1], ends[3], float64(max(width, 1)))
	if !r.open(canv, kind, col, top, bottom) {
		return
	}

	r.words = append(r.words, floatWord(ends[0]), floatWord(ends[1]), floatWord(ends[2]), floatWord(ends[3]))

	if kind != opLineAA {
		r.words = append(r.words, intWord(width))
	}

	if kind == opBlendLineAA {
		r.words = append(r.words, floatWord(alpha))
	}
}

// circle records every ring and disc: centre and radius, then the extras
// in the order the primitive takes them.
func (r *Recorder) circle(canv *Canvas, kind op, centerX, centerY, radius, width int, col color.RGBA, extra ...uint64) {
	top, bottom := circleRows(centerY, radius, width)
	if r.open(canv, kind, col, top, bottom) {
		r.words = append(r.words, intWord(centerX), intWord(centerY), intWord(radius))
		r.words = append(r.words, extra...)
	}
}

//nolint:varnamelen // the three vertices, as FillTriangle names them.
func (r *Recorder) triangle(canv *Canvas, x0, y0, x1, y1, x2, y2 int, col color.RGBA) {
	if r.open(canv, opFillTriangle, col, min(y0, y1, y2), max(y0, y1, y2)+1) {
		r.words = append(r.words, intWord(x0), intWord(y0), intWord(x1), intWord(y1), intWord(x2), intWord(y2))
	}
}

// ringSpan is where rings copies a set of rings to, and the rows their
// points span, top inclusive and bottom exclusive, which is every row an
// edge between them can cross.
type ringSpan struct {
	points, lengths int
	top, bottom     int
}

// rings copies rings into the arenas.
func (r *Recorder) rings(rings [][]image.Point) ringSpan {
	span := ringSpan{points: len(r.points), lengths: len(r.ints), top: math.MaxInt, bottom: math.MinInt}

	for _, ring := range rings {
		r.ints = append(r.ints, len(ring))
		r.points = append(r.points, ring...)

		for _, point := range ring {
			span.top, span.bottom = min(span.top, point.Y), max(span.bottom, point.Y)
		}
	}

	return span
}

// polygon records FillPolygon and BlendPolygon. The clip is stored cut to
// the canvas's frame, which changes neither the frame the edges are built
// against nor the area painted.
func (r *Recorder) polygon(
	canv *Canvas, kind op, rings [][]image.Point, clip image.Rectangle, col color.RGBA, alpha float64,
) {
	area := clip.Intersect(canv.frame)
	if area.Empty() {
		return
	}

	span := r.rings(rings)

	if !r.open(canv, kind, col, max(span.top, area.Min.Y), min(span.bottom, area.Max.Y)) {
		r.points, r.ints = r.points[:span.points], r.ints[:span.lengths]

		return
	}

	r.rectWords(area)
	r.words = append(r.words, intWord(span.points), intWord(span.lengths), intWord(len(rings)))

	if kind == opBlendPolygon {
		r.words = append(r.words, floatWord(alpha))
	}
}

func (r *Recorder) quad(
	canv *Canvas, quad [quadEdges]image.Point, clip image.Rectangle, col color.RGBA, alpha float64,
) {
	area := clip.Intersect(canv.frame)
	if area.Empty() {
		return
	}

	top, bottom, narrow := quad[0].Y, quad[0].Y, true
	for _, point := range quad {
		top, bottom, narrow = min(top, point.Y), max(bottom, point.Y), narrow && fits32(point)
	}

	kind := opBlendQuadWide
	if narrow {
		kind = opBlendQuad
	}

	if !r.open(canv, kind, col, max(top, area.Min.Y), min(bottom, area.Max.Y)) {
		return
	}

	r.rectWords(area)
	r.words = append(r.words, floatWord(alpha))

	for _, point := range quad {
		if narrow {
			r.words = append(r.words, pairWord(point.X, point.Y))
		} else {
			r.words = append(r.words, intWord(point.X), intWord(point.Y))
		}
	}
}

// layers records FillLayersZoned. Per layer the ints arena holds its ring
// count, where its inks start and how many, then its ring lengths; after the
// layers, the zones' count and lengths. A layer without inks paints nothing,
// so it keeps its place with no rings.
func (r *Recorder) layers(canv *Canvas, layers []ZonedLayer, zones [][]image.Point, clip image.Rectangle) {
	area := clip.Intersect(canv.frame)
	if area.Empty() {
		return
	}

	points, ints, inks := len(r.points), len(r.ints), len(r.inks)
	top, bottom := math.MaxInt, math.MinInt

	for _, layer := range layers {
		if len(layer.Inks) == 0 {
			r.ints = append(r.ints, 0, len(r.inks), 0)

			continue
		}

		r.ints = append(r.ints, len(layer.Rings), len(r.inks), len(layer.Inks))
		r.inks = append(r.inks, layer.Inks...)

		span := r.rings(layer.Rings)
		top, bottom = min(top, span.top), max(bottom, span.bottom)
	}

	r.ints = append(r.ints, len(zones))
	r.rings(zones)

	if !r.open(canv, opLayers, color.RGBA{}, max(top, area.Min.Y), min(bottom, area.Max.Y)) {
		r.points, r.ints, r.inks = r.points[:points], r.ints[:ints], r.inks[:inks]

		return
	}

	r.rectWords(area)
	r.words = append(r.words, intWord(points), intWord(ints), intWord(len(layers)))
}

func (r *Recorder) clearRows(canv *Canvas, rows []color.RGBA, rest color.RGBA, skip []bool) {
	// A canvas always has a row, so open always writes the header here.
	r.open(canv, opClearRows, rest, canv.img.Rect.Min.Y, canv.img.Rect.Max.Y)

	// Entries past the canvas's last row are never read, so they are not
	// copied.
	reach := canv.img.Rect.Max.Y - canv.frame.Min.Y
	rows, skip = rows[:min(len(rows), reach)], skip[:min(len(skip), reach)]

	r.words = append(r.words, intWord(len(r.inks)), intWord(len(rows)), intWord(len(r.flags)), intWord(len(skip)))
	r.inks = append(r.inks, rows...)
	r.flags = append(r.flags, skip...)
}

func (r *Recorder) paintRows(canv *Canvas, painter RowPainter, top, bottom int) {
	if r.open(canv, opPaintRows, color.RGBA{}, top, bottom) {
		r.words = append(r.words, intWord(len(r.painters)), intWord(top), intWord(bottom))
		r.painters = append(r.painters, painter)
	}
}

// ringHeads appends count ring headers over the point arena to dst and
// returns them, with where the next points and lengths start.
func (p *page) ringHeads(dst [][]image.Point, points, lengths, count int) ([][]image.Point, int, int) {
	for index := range count {
		size := p.ints[lengths+index]
		dst = append(dst, p.points[points:points+size:points+size])
		points += size
	}

	return dst, points, lengths + count
}

// replayLayers rebuilds a FillLayersZoned call from the arenas and makes it.
func (p *page) replayLayers(worker *bandWorker, body []uint64) {
	points, next, count := wordInt(body[2]), wordInt(body[3]), wordInt(body[4])

	// The ring headers all go in first and the layers slice them after, so
	// a header list that grows cannot leave a layer on its old storage.
	worker.rings, worker.refs, worker.layers = worker.rings[:0], worker.refs[:0], worker.layers[:0]

	for range count {
		rings, ink, inks := p.ints[next], p.ints[next+1], p.ints[next+2]
		from := len(worker.rings)
		worker.rings, points, next = p.ringHeads(worker.rings, points, next+3, rings)
		worker.refs = append(worker.refs, layerRef{from: from, to: len(worker.rings), ink: ink, inks: inks})
	}

	zones := len(worker.rings)
	worker.rings, _, _ = p.ringHeads(worker.rings, points, next+1, p.ints[next])

	for _, ref := range worker.refs {
		worker.layers = append(worker.layers, ZonedLayer{
			Rings: worker.rings[ref.from:ref.to:ref.to],
			Inks:  p.inks[ref.ink : ref.ink+ref.inks : ref.ink+ref.inks],
		})
	}

	worker.canv.FillLayersZoned(worker.layers, worker.rings[zones:], wordRect(body))
}

// layerRef is where one layer's rings and inks sit while replayLayers
// rebuilds the call.
type layerRef struct{ from, to, ink, inks int }

// bandWorker is what one band owns: a canvas header pointed at the band for
// each command, with its own fill scratch, and the headers recorded
// arguments are rebuilt into.
type bandWorker struct {
	img    image.RGBA
	canv   *Canvas
	rings  [][]image.Point
	layers []ZonedLayer
	refs   []layerRef
}

func newBandWorker() *bandWorker {
	worker := &bandWorker{}
	worker.canv = &Canvas{img: &worker.img, link: &link{root: &worker.img}}

	return worker
}

// replayBand runs one band's commands in record order, each on the band's
// canvas pointed at the command's window cut to the band. It is the work the
// crew shares out, so it runs on several goroutines at once, never twice for
// one band at a time. It reads the page in playing and nothing of the page
// being recorded.
func (r *Recorder) replayBand(_, band int) {
	from := r.playing
	worker := r.scratch[band]
	rows := r.root.Rect
	rows.Min.Y, rows.Max.Y = r.bandStart(band), r.bandStart(band+1)

	for _, offset := range from.lists[band] {
		head := from.words[offset]
		win := from.windows[windowOf(head)]

		// Never empty: a command is listed only in the bands its rows,
		// already cut to its window, reach.
		area := win.rect.Intersect(rows)

		worker.img.Pix = r.root.Pix[r.root.PixOffset(area.Min.X, area.Min.Y):]
		worker.img.Stride = r.root.Stride
		worker.img.Rect = area
		worker.canv.frame = win.frame

		r.table[opOf(head)](from, worker, from.words[offset+1:], colourOf(head))
	}
}
