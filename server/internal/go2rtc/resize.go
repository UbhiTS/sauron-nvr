package go2rtc

import (
	"bytes"
	"image"
	"image/jpeg"
	"sync"
)

var jpegBufPool = sync.Pool{
	New: func() any { return bytes.NewBuffer(make([]byte, 0, 32*1024)) },
}

// ResizeJPEG downscales a JPEG in memory to at most maxWidth using direct YCbCr 4:2:0 integer sampling.
func ResizeJPEG(raw []byte, maxWidth, quality int) ([]byte, bool) {
	if len(raw) < 64 || maxWidth <= 0 {
		return raw, false
	}
	maxWidth = max(120, min(1920, maxWidth))
	if quality < 40 || quality > 95 {
		quality = 74
	}
	// Fast header check avoids full decode when already <= maxWidth.
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw)); err != nil || cfg.Width <= maxWidth || cfg.Width <= 0 || cfg.Height <= 0 {
		return raw, false
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return raw, false
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= maxWidth || srcW <= 0 || srcH <= 0 {
		return raw, false
	}
	dstW, dstH := maxWidth, max(1, (srcH*maxWidth+srcW/2)/srcW)
	sxMap := make([]int, dstW)
	for dx := range sxMap {
		sxMap[dx] = min(b.Max.X-1, b.Min.X+((dx*2+1)*srcW)/(dstW*2))
	}

	var encoded image.Image
	if src, ok := img.(*image.YCbCr); ok {
		dst := image.NewYCbCr(image.Rect(0, 0, dstW, dstH), image.YCbCrSubsampleRatio420)
		for dy := 0; dy < dstH; dy++ {
			sy := min(b.Max.Y-1, b.Min.Y+((dy*2+1)*srcH)/(dstH*2))
			dRow, sOff := dst.Y[dy*dst.YStride:dy*dst.YStride+dstW], (sy-src.Rect.Min.Y)*src.YStride
			for dx, sx := range sxMap {
				dRow[dx] = src.Y[sOff+(sx-src.Rect.Min.X)]
			}
		}
		cw, ch := (dstW+1)/2, (dstH+1)/2
		for cy := 0; cy < ch; cy++ {
			sy := min(b.Max.Y-1, b.Min.Y+((cy*4+1)*srcH)/(dstH*2))
			dOff := cy * dst.CStride
			for cx := 0; cx < cw; cx++ {
				ci := src.COffset(sxMap[cx*2], sy)
				dst.Cb[dOff+cx], dst.Cr[dOff+cx] = src.Cb[ci], src.Cr[ci]
			}
		}
		encoded = dst
	} else {
		dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
		for dy := 0; dy < dstH; dy++ {
			sy, rowOff := min(b.Max.Y-1, b.Min.Y+((dy*2+1)*srcH)/(dstH*2)), dy*dst.Stride
			for dx, sx := range sxMap {
				r, g, bl, _ := img.At(sx, sy).RGBA()
				p := rowOff + dx*4
				dst.Pix[p], dst.Pix[p+1], dst.Pix[p+2], dst.Pix[p+3] = uint8(r>>8), uint8(g>>8), uint8(bl>>8), 255
			}
		}
		encoded = dst
	}

	buf := jpegBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= 512*1024 {
			jpegBufPool.Put(buf)
		}
	}()
	if err := jpeg.Encode(buf, encoded, &jpeg.Options{Quality: quality}); err != nil {
		return raw, false
	}
	out := make([]byte, buf.Len())
	copy(out, buf.Bytes())
	return out, true
}

// IsFlatGrayJPEG returns true when a tiny JPEG decodes to a near-constant mid-gray frame (YUV ~128),
// catching FFmpeg mid-GOP HEVC concealment frames before they can pollute the SWR snapshot cache.
func IsFlatGrayJPEG(raw []byte) bool {
	if len(raw) >= 8192 || len(raw) < 64 {
		return false
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	yc, ok := img.(*image.YCbCr)
	if !ok || len(yc.Y) == 0 {
		return false
	}
	minY, maxY := uint8(255), uint8(0)
	step := max(1, len(yc.Y)/512)
	for i := 0; i < len(yc.Y); i += step {
		v := yc.Y[i]
		if v < minY {
			minY = v
		}
		if v > maxY {
			maxY = v
		}
	}
	return int(maxY)-int(minY) <= 28 && minY >= 110 && maxY <= 146
}
