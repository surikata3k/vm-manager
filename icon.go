package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"math"
)

var stateColors = map[VMState]color.RGBA{
	StateOn:        {46, 160, 67, 255},   // green
	StateSuspended: {235, 140, 20, 255},  // orange
	StateOff:       {128, 128, 128, 255}, // grey
}

// overallState is the colour of the tray icon: on if any VM is running,
// suspended if none is running but some are suspended, otherwise off.
func overallState(vms []VM) VMState {
	st := StateOff
	for _, v := range vms {
		if v.State == StateOn {
			return StateOn
		}
		if v.State == StateSuspended {
			st = StateSuspended
		}
	}
	return st
}

// dotIcon is a filled circle, for the VM entries of the tray menu.
func dotIcon(s VMState) []byte {
	return encodeICO(drawDot(16, stateColors[s]), drawDot(32, stateColors[s]))
}

// trayIcon is a small monitor, for the tray itself.
func trayIcon(s VMState) []byte {
	return encodeICO(drawMonitor(16, stateColors[s]), drawMonitor(32, stateColors[s]))
}

func drawDot(size int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	center := float64(size) / 2
	radius := float64(size) * 0.36
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			d := math.Hypot(float64(x)+0.5-center, float64(y)+0.5-center)
			cover := math.Max(0, math.Min(1, radius+0.5-d)) // anti-aliased edge
			if cover > 0 {
				img.SetRGBA(x, y, color.RGBA{c.R, c.G, c.B, uint8(cover * 255)})
			}
		}
	}
	return img
}

func drawMonitor(size int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	s := float64(size) / 64 // drawn on a 64×64 grid
	rect := func(x0, y0, x1, y1 float64, col color.RGBA) {
		for y := int(y0 * s); y < int(math.Ceil(y1*s)); y++ {
			for x := int(x0 * s); x < int(math.Ceil(x1*s)); x++ {
				img.SetRGBA(x, y, col)
			}
		}
	}
	rect(2, 6, 62, 46, c)                            // frame
	rect(9, 13, 55, 39, color.RGBA{25, 25, 25, 255}) // screen
	rect(26, 46, 38, 53, c)                          // neck
	rect(14, 53, 50, 60, c)                          // base
	return img
}

// encodeICO writes the images as a classic (BMP-based) .ico file, which is what
// Windows' LoadImage expects for the tray and its menu items.
func encodeICO(imgs ...*image.RGBA) []byte {
	var body [][]byte
	for _, img := range imgs {
		body = append(body, icoBitmap(img))
	}
	var buf bytes.Buffer
	le := func(v any) { binary.Write(&buf, binary.LittleEndian, v) }
	le(uint16(0))         // reserved
	le(uint16(1))         // type: icon
	le(uint16(len(imgs))) // count
	offset := uint32(6 + 16*len(imgs))
	for i, img := range imgs {
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		buf.WriteByte(byte(w % 256))
		buf.WriteByte(byte(h % 256))
		buf.WriteByte(0) // palette colours
		buf.WriteByte(0) // reserved
		le(uint16(1))    // planes
		le(uint16(32))   // bits per pixel
		le(uint32(len(body[i])))
		le(offset)
		offset += uint32(len(body[i]))
	}
	for _, b := range body {
		buf.Write(b)
	}
	return buf.Bytes()
}

func icoBitmap(img *image.RGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	maskStride := ((w + 31) / 32) * 4
	var buf bytes.Buffer
	le := func(v any) { binary.Write(&buf, binary.LittleEndian, v) }
	// BITMAPINFOHEADER; the height counts the colour image plus the AND mask.
	le(uint32(40))
	le(int32(w))
	le(int32(2 * h))
	le(uint16(1))
	le(uint16(32))
	le(uint32(0))
	le(uint32(w*h*4 + maskStride*h))
	le(int32(0))
	le(int32(0))
	le(uint32(0))
	le(uint32(0))
	for y := h - 1; y >= 0; y-- { // bottom-up, BGRA
		for x := 0; x < w; x++ {
			// The images here hold straight (not premultiplied) alpha, as the .ico wants.
			p := img.RGBAAt(x, y)
			buf.Write([]byte{p.B, p.G, p.R, p.A})
		}
	}
	for y := h - 1; y >= 0; y-- { // AND mask: 1 = transparent
		row := make([]byte, maskStride)
		for x := 0; x < w; x++ {
			if img.RGBAAt(x, y).A == 0 {
				row[x/8] |= 0x80 >> (x % 8)
			}
		}
		buf.Write(row)
	}
	return buf.Bytes()
}
