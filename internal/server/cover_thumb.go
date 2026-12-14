package server

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"strings"
)

// Limit concurrent full-res cover decodes to protect 256MB containers against OOM spikes
// when a user opens a brand-new shelf with dozens of uncached covers simultaneously.
var coverThumbSem = make(chan struct{}, 2)

// makeCoverThumbnail shrinks large JPEG/PNG cover images to maxWidth=360px JPEG (q=82)
// using pure Go stdlib with typed pixel fast-paths and fixed-point bilinear math
// (~3MB -> ~25KB, 5-10x faster than interface src.At() calls with zero external deps).
func makeCoverThumbnail(data []byte, contentType string) ([]byte, string) {
	if len(data) < 60*1024 || len(data) > 12<<20 {
		return data, contentType
	}
	low := strings.ToLower(contentType)
	if !strings.Contains(low, "jpeg") && !strings.Contains(low, "jpg") && !strings.Contains(low, "png") {
		return data, contentType
	}

	coverThumbSem <- struct{}{}
	defer func() { <-coverThumbSem }()

	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, contentType
	}
	bounds := src.Bounds()
	sw, sh := bounds.Dx(), bounds.Dy()
	if sw <= 0 || sh <= 0 {
		return data, contentType
	}

	const maxW = 360
	dw, dh := sw, sh
	if sw > maxW {
		dw = maxW
		dh = int(int64(sh) * int64(maxW) / int64(sw))
		if dh < 1 {
			dh = 1
		}
	}

	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	switch img := src.(type) {
	case *image.YCbCr:
		scaleBilinearYCbCr(dst, img, bounds, sw, sh, dw, dh)
	case *image.RGBA:
		scaleBilinearRGBA(dst, img.Pix, img.Stride, bounds, sw, sh, dw, dh)
	case *image.NRGBA:
		scaleBilinearRGBA(dst, img.Pix, img.Stride, bounds, sw, sh, dw, dh)
	default:
		scaleBilinearGeneric(dst, src, bounds, sw, sh, dw, dh)
	}

	var buf bytes.Buffer
	buf.Grow(32 * 1024)
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 82}); err != nil {
		return data, contentType
	}
	if buf.Len() >= len(data) {
		return data, contentType
	}
	return buf.Bytes(), "image/jpeg"
}

func precomputeAxis(dstLen, srcLen int) (i0, i1, w0, w1 []int) {
	i0 = make([]int, dstLen)
	i1 = make([]int, dstLen)
	w0 = make([]int, dstLen)
	w1 = make([]int, dstLen)
	if dstLen <= 1 || srcLen <= 1 {
		for i := 0; i < dstLen; i++ {
			w0[i] = 256
		}
		return
	}
	// Fixed-point 8-bit fractional weight (0..256)
	scale := ((srcLen - 1) << 16) / (dstLen - 1)
	for i := 0; i < dstLen; i++ {
		pos := i * scale
		p0 := pos >> 16
		p1 := p0 + 1
		if p1 >= srcLen {
			p1 = srcLen - 1
		}
		frac := (pos >> 8) & 0xff
		i0[i] = p0
		i1[i] = p1
		w1[i] = frac
		w0[i] = 256 - frac
	}
	return
}

func scaleBilinearRGBA(dst *image.RGBA, srcPix []byte, srcStride int, bounds image.Rectangle, sw, sh, dw, dh int) {
	x0s, x1s, wx0s, wx1s := precomputeAxis(dw, sw)
	y0s, y1s, wy0s, wy1s := precomputeAxis(dh, sh)

	for y := 0; y < dh; y++ {
		row0 := y0s[y] * srcStride
		row1 := y1s[y] * srcStride
		wy0, wy1 := wy0s[y], wy1s[y]
		dRow := y * dst.Stride

		for x := 0; x < dw; x++ {
			o00 := row0 + x0s[x]*4
			o10 := row0 + x1s[x]*4
			o01 := row1 + x0s[x]*4
			o11 := row1 + x1s[x]*4
			wx0, wx1 := wx0s[x], wx1s[x]

			w00 := wx0 * wy0
			w10 := wx1 * wy0
			w01 := wx0 * wy1
			w11 := wx1 * wy1

			di := dRow + x*4
			dst.Pix[di+0] = uint8((int(srcPix[o00+0])*w00 + int(srcPix[o10+0])*w10 + int(srcPix[o01+0])*w01 + int(srcPix[o11+0])*w11) >> 16)
			dst.Pix[di+1] = uint8((int(srcPix[o00+1])*w00 + int(srcPix[o10+1])*w10 + int(srcPix[o01+1])*w01 + int(srcPix[o11+1])*w11) >> 16)
			dst.Pix[di+2] = uint8((int(srcPix[o00+2])*w00 + int(srcPix[o10+2])*w10 + int(srcPix[o01+2])*w01 + int(srcPix[o11+2])*w11) >> 16)
			dst.Pix[di+3] = 255
		}
	}
}

func scaleBilinearYCbCr(dst *image.RGBA, src *image.YCbCr, bounds image.Rectangle, sw, sh, dw, dh int) {
	x0s, x1s, wx0s, wx1s := precomputeAxis(dw, sw)
	y0s, y1s, wy0s, wy1s := precomputeAxis(dh, sh)
	minX, minY := bounds.Min.X, bounds.Min.Y

	for y := 0; y < dh; y++ {
		sy0 := minY + y0s[y]
		sy1 := minY + y1s[y]
		wy0, wy1 := wy0s[y], wy1s[y]
		dRow := y * dst.Stride

		for x := 0; x < dw; x++ {
			sx0 := minX + x0s[x]
			sx1 := minX + x1s[x]

			r00, g00, b00 := ycbcrPixelRGB(src, sx0, sy0)
			r10, g10, b10 := ycbcrPixelRGB(src, sx1, sy0)
			r01, g01, b01 := ycbcrPixelRGB(src, sx0, sy1)
			r11, g11, b11 := ycbcrPixelRGB(src, sx1, sy1)

			wx0, wx1 := wx0s[x], wx1s[x]
			w00 := wx0 * wy0
			w10 := wx1 * wy0
			w01 := wx0 * wy1
			w11 := wx1 * wy1

			di := dRow + x*4
			dst.Pix[di+0] = uint8((r00*w00 + r10*w10 + r01*w01 + r11*w11) >> 16)
			dst.Pix[di+1] = uint8((g00*w00 + g10*w10 + g01*w01 + g11*w11) >> 16)
			dst.Pix[di+2] = uint8((b00*w00 + b10*w10 + b01*w01 + b11*w11) >> 16)
			dst.Pix[di+3] = 255
		}
	}
}

func ycbcrPixelRGB(src *image.YCbCr, x, y int) (int, int, int) {
	yi := src.YOffset(x, y)
	ci := src.COffset(x, y)
	r, g, b := color.YCbCrToRGB(src.Y[yi], src.Cb[ci], src.Cr[ci])
	return int(r), int(g), int(b)
}

func scaleBilinearGeneric(dst *image.RGBA, src image.Image, bounds image.Rectangle, sw, sh, dw, dh int) {
	x0s, x1s, wx0s, wx1s := precomputeAxis(dw, sw)
	y0s, y1s, wy0s, wy1s := precomputeAxis(dh, sh)
	minX, minY := bounds.Min.X, bounds.Min.Y

	for y := 0; y < dh; y++ {
		sy0 := minY + y0s[y]
		sy1 := minY + y1s[y]
		wy0, wy1 := wy0s[y], wy1s[y]
		dRow := y * dst.Stride

		for x := 0; x < dw; x++ {
			sx0 := minX + x0s[x]
			sx1 := minX + x1s[x]

			r00, g00, b00, _ := src.At(sx0, sy0).RGBA()
			r10, g10, b10, _ := src.At(sx1, sy0).RGBA()
			r01, g01, b01, _ := src.At(sx0, sy1).RGBA()
			r11, g11, b11, _ := src.At(sx1, sy1).RGBA()

			wx0, wx1 := wx0s[x], wx1s[x]
			w00 := wx0 * wy0
			w10 := wx1 * wy0
			w01 := wx0 * wy1
			w11 := wx1 * wy1

			di := dRow + x*4
			dst.Pix[di+0] = uint8((int(r00>>8)*w00 + int(r10>>8)*w10 + int(r01>>8)*w01 + int(r11>>8)*w11) >> 16)
			dst.Pix[di+1] = uint8((int(g00>>8)*w00 + int(g10>>8)*w10 + int(g01>>8)*w01 + int(g11>>8)*w11) >> 16)
			dst.Pix[di+2] = uint8((int(b00>>8)*w00 + int(b10>>8)*w10 + int(b01>>8)*w01 + int(b11>>8)*w11) >> 16)
			dst.Pix[di+3] = 255
		}
	}
}
