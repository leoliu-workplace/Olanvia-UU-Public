package main

import "runtime"

type displaySize struct{ Width, Height int }

func (s displaySize) valid() bool {
	w, h := s.Width, s.Height
	// Optional smaller phone mode on managed Windows installations. Keep
	// the normal minimum elsewhere, especially for 2x logical Mac desktops.
	if runtime.GOOS == "windows" && min(w, h) == 880 && max(w, h) == 1912 {
		return true
	}
	return min(w, h) >= 1080 && max(w, h) <= 3072 && w%4 == 0 && h%4 == 0 &&
		w*h <= 4200000 && max(w, h)*2 <= min(w, h)*5
}

func preferredDisplaySize(size *displaySize) displaySize {
	if size != nil && size.valid() {
		return *size
	}
	return displaySize{2360, 1640}
}

// A quality preset describes a landscape image. For a portrait extension
// preserve the short edge, within the common hardware encoder's 2160-line
// limit. Do not upscale a smaller source or change primary-screen policy.
func streamHeight(p Panel, height int) int {
	if !p.Primary && p.Height > p.Width && p.Width > 1 {
		// Round up to whole NV12 chroma pairs. Rounding down twice would
		// turn a 1080-wide portrait preset into an unnecessary 1078.
		height = min(2160, 2*((height*p.Height+2*p.Width-1)/(2*p.Width)))
	}
	return min(height, p.Height)
}

// Coordinates in an input packet are always relative to one authorized
// display. A client cannot supply a desktop origin or an arbitrary monitor ID.
func logicalSize(p Panel) (int, int) {
	if p.PointWidth > 0 && p.PointHeight > 0 {
		return p.PointWidth, p.PointHeight
	}
	return p.Width, p.Height
}

// Called with panelUse held. Only a controller on the main screen can opt in
// to crossing into the one adjacent desktop created by this instance.
func adjacentPanel(d Display, p Panel, q Request) *Panel {
	if q.View || q.InputVersion != 1 || q.CrossPanel == "" || !p.Primary || !d.Managed ||
		!d.Input || len(d.Panels) != 2 || q.CrossPanel != ownedPanelID(d) {
		return nil
	}
	return neighboringScreen(d.Panels, p, q.CrossPanel)
}

func neighboringScreen(panels []Panel, main Panel, id string) *Panel {
	if len(panels) != 2 || !main.Primary || main.ID == id || id == "" {
		return nil
	}
	a, b := panels[0], panels[1]
	if b.Primary {
		a, b = b, a
	}
	if a != main || b.Primary || b.ID != id {
		return nil
	}
	aw, ah := logicalSize(a)
	bw, bh := logicalSize(b)
	if min(aw, ah, bw, bh) < 2 || max(aw, ah, bw, bh) > 32768 ||
		(a.Left+aw != b.Left && b.Left+bw != a.Left) ||
		max(a.Top, b.Top) >= min(a.Top+ah, b.Top+bh) {
		return nil
	}
	return &b
}
