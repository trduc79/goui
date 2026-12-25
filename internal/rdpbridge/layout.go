package rdpbridge

import "image"

// The billboard's layout: the code at the top left, a strip to its right that
// stays empty (the host's focus click and the resting pointer go there, since a
// pointer on a small module hides it), then the debug log, the version line and
// the button bar below. Everything here is pure, so tests check it without a
// window.

const (
	// MinBoardWidth is the narrowest default billboard: three buttons fit in it.
	MinBoardWidth = 260
	// boardClickStrip is the room right of the code's picture for the click.
	boardClickStrip = 44
	// versionLineHeight is the line above the button bar that holds the build.
	versionLineHeight = 20

	buttonGap      = 8
	buttonMaxWidth = 150
	buttonHeight   = 32
)

// BoardSize is the default billboard size for a code of codeSide pixels with
// logLines debug lines (0 = no log), without the button bar, which is
// ButtonBarHeight more.
func BoardSize(codeSide, logLines int) (w, h int) {
	w = max(MinBoardWidth, codeSide+boardClickStrip)
	h = codeSide + versionLineHeight
	if logLines > 0 {
		h += logGap + min(logLines, logMaxLines)*logLineHeight + 4
	}
	return w, h
}

// boardLayout is where the parts below the code go in a w x h window (h with
// the button bar) whose code is codeH pixels tall.
type boardLayout struct {
	Bar, Version        image.Rectangle // Version is empty when there is no room
	Stop, Restart, Menu image.Rectangle
}

func layoutBoard(w, h, codeH int) boardLayout {
	barTop := h - ButtonBarHeight
	bw := min(buttonMaxWidth, (w-4*buttonGap)/3)
	button := func(i int) image.Rectangle {
		x, y := buttonGap+i*(bw+buttonGap), barTop+6
		return image.Rect(x, y, x+bw, y+buttonHeight)
	}
	l := boardLayout{Bar: image.Rect(0, barTop, w, h), Stop: button(0), Restart: button(1), Menu: button(2)}
	if barTop-versionLineHeight >= codeH {
		l.Version = image.Rect(buttonGap, barTop-versionLineHeight, w-buttonGap, barTop)
	}
	return l
}

const (
	menuColumns = 3
	menuRows    = 2
)

// menuCells are the cells of the open menu: n of them, at the bottom of the
// window and never above codeH, so the menu cannot cover the code or take the
// host's click beside it. At most menuColumns*menuRows cells.
func menuCells(w, h, codeH, n int) []image.Rectangle {
	n = min(n, menuColumns*menuRows)
	const gap = 2
	cellH := min(buttonHeight, (h-codeH-(menuRows+1)*gap)/menuRows)
	cellW := (w - (menuColumns+1)*buttonGap) / menuColumns
	top := h - menuRows*(cellH+gap)
	cells := make([]image.Rectangle, 0, n)
	for i := range n {
		x := buttonGap + (i%menuColumns)*(cellW+buttonGap)
		y := top + (i/menuColumns)*(cellH+gap)
		cells = append(cells, image.Rect(x, y, x+cellW, y+cellH))
	}
	return cells
}

// clickOffset is where, relative to the session window, the host clicks to give
// the billboard focus: right of the code, near its top edge, past its quiet
// margin. The mouse pointer is part of the captured screen: resting on a small
// code it hides modules, and a large pointer hangs down and to the right of the
// click point, so from there it falls on empty screen. box is the code's
// outline; an eighth of it covers the quiet margin of both the small (2 module)
// and the older (4 module) code.
func clickOffset(box image.Rectangle) (x, y int) {
	margin := box.Dx() / 8
	return box.Max.X + margin*3/4, box.Min.Y + margin/2
}

// restPoint is where the pointer is put after a click on the code itself (the
// spot beside it was not clickable): below and right of the code, kept inside
// bounds, so it does not rest on the code.
func restPoint(box, bounds image.Rectangle) image.Point {
	margin := box.Dx() / 8
	p := image.Pt(box.Max.X+margin, box.Max.Y+margin)
	p.X = max(bounds.Min.X, min(p.X, bounds.Max.X-1))
	p.Y = max(bounds.Min.Y, min(p.Y, bounds.Max.Y-1))
	return p
}

// dockPlaces puts the tab in a corner (br, bl, tr or tl) of the work area and
// the billboard beside it, along the same edge, so neither covers the other.
func dockPlaces(work image.Rectangle, corner string, margin int, board, tab image.Point) (boardAt, tabAt image.Point) {
	right, bottom := corner == "br" || corner == "tr", corner == "br" || corner == "bl"
	edge := func(size image.Point, inset int) image.Point {
		p := image.Pt(work.Min.X+margin+inset, work.Min.Y+margin)
		if right {
			p.X = work.Max.X - margin - inset - size.X
		}
		if bottom {
			p.Y = work.Max.Y - margin - size.Y
		}
		return p
	}
	return edge(board, tab.X+buttonGap), edge(tab, 0)
}

// DockPlaces is dockPlaces for a board of w x h (with the button bar) and a tab
// that greets or not (TabSize).
func DockPlaces(work image.Rectangle, corner string, margin, w, h int, greet bool) (boardAt, tabAt image.Point) {
	tw, th := TabSize(greet)
	return dockPlaces(work, corner, margin, image.Pt(w, h), image.Pt(tw, th))
}
