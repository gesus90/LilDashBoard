package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	thumbEdge   = 640
	thumbPixels = 24_000_000
	thumbBytes  = 60_000
	// @ kann in safeFileName nicht vorkommen. Umbenennen und Löschen des
	// ganzen ID-Ordners nimmt den Cache automatisch mit.
	thumbName = "@thumb-v1"
)

// Nur eine große Dekodierung gleichzeitig. Cachetreffer, Downloads und der
// Chat-Hub warten weder auf den Dekoder noch auf die Übertragung zum Browser.
var thumbSlot = make(chan struct{}, 1)

func (f *chatFiles) serveThumbnail(w http.ResponseWriter, r *http.Request, a savedFile, file *os.File, fi os.FileInfo) {
	data := f.thumbnail(r.Context(), a, file, fi)
	if len(data) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h := w.Header()
	h.Set("Content-Type", http.DetectContentType(data))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	// Auch bei 304 muss das Gerät noch angemeldet und die Datei vorhanden sein.
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", `"`+a.ID+thumbName+`"`)
	http.ServeContent(w, r, thumbName, time.Time{}, bytes.NewReader(data))
}

func (f *chatFiles) thumbnail(ctx context.Context, a savedFile, file *os.File, fi os.FileInfo) []byte {
	path := filepath.Join(a.Folder, a.ID, thumbName)
	cached := func() []byte {
		in, err := regularFile(f.dir, path)
		if err != nil {
			return nil
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil || info.Size() > thumbBytes || info.ModTime().Before(fi.ModTime()) {
			return nil
		}
		b, err := io.ReadAll(io.LimitReader(in, thumbBytes+1))
		if err == nil && len(b) <= thumbBytes {
			switch http.DetectContentType(b) {
			case "image/jpeg", "image/png":
				return b
			}
		}
		return nil
	}
	if b := cached(); b != nil {
		return b
	}
	select {
	case thumbSlot <- struct{}{}:
		defer func() { <-thumbSlot }()
	case <-ctx.Done():
		return nil
	}
	if b := cached(); b != nil {
		return b
	}
	b := makeThumbnail(file, fi.Size(), a.MIME)
	if len(b) == 0 {
		return nil
	}
	// Nur im vorhandenen Ordner schreiben, keine gelöschten Anhänge neu anlegen.
	root, err := os.OpenRoot(f.dir)
	if err == nil {
		defer root.Close()
		tmp := path + "-" + rand.Text()
		if out, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err == nil {
			_, err = out.Write(b)
			if out.Close() != nil || err != nil || root.Rename(tmp, path) != nil {
				root.Remove(tmp)
			}
		}
	}
	return b
}

func makeThumbnail(src io.ReaderAt, size int64, mime string) []byte {
	if size > 64*mib {
		return nil
	}
	r := io.NewSectionReader(src, 0, size)
	cfg, _, err := image.DecodeConfig(r)
	if err != nil || !thumbSizeOK(cfg.Width, cfg.Height) {
		return nil
	}
	orientation, frame := imageMetadata(src, size, mime)
	r.Seek(0, io.SeekStart)
	var reader io.Reader = r
	if frame != nil {
		reader = frame
	}
	// Bei GIF genügt der erste Frame. WebP-Animationen liefern oben einen
	// eigenen, ebenfalls größenbeschränkten WebP-Stream für das erste Bild.
	img, _, err := image.Decode(reader)
	if err != nil {
		return nil
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if !thumbSizeOK(w, h) {
		return nil
	}
	// Ein Zwischenschritt mittelt feine Muster und Bildrauschen vor dem
	// Komprimieren, ohne einen Filter über das ganze Original zu legen.
	if max(w, h) >= 3*thumbEdge {
		img = scaledThumbnail(img, 2*thumbEdge)
	}
	small := orientThumbnail(scaledThumbnail(img, thumbEdge), orientation)
	var b bytes.Buffer
	for {
		b.Reset()
		if small.Opaque() {
			err = jpeg.Encode(&b, small, &jpeg.Options{Quality: 76})
		} else {
			err = png.Encode(&b, small)
		}
		if err != nil {
			return nil
		}
		if b.Len() <= thumbBytes {
			return b.Bytes()
		}
		// Detailreiche transparente PNGs behalten ihren Alphakanal.
		small = scaledThumbnail(small, max(small.Rect.Dx(), small.Rect.Dy())*3/4)
	}
}

func scaledThumbnail(img image.Image, edge int) *image.RGBA {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	long := max(w, h)
	edge = min(edge, long)
	rect := image.Rect(0, 0, max(1, w*edge/long), max(1, h*edge/long))
	dst := image.NewRGBA(rect)
	draw.ApproxBiLinear.Scale(dst, rect, img, img.Bounds(), draw.Src, nil)
	return dst
}

func thumbSizeOK(w, h int) bool {
	return w > 0 && h > 0 && w <= 32768 && h <= 32768 && w <= thumbPixels/h
}

func orientThumbnail(src *image.RGBA, orientation int) *image.RGBA {
	if orientation < 2 || orientation > 8 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	rect := src.Rect
	if orientation >= 5 {
		rect = image.Rect(0, 0, h, w)
	}
	dst := image.NewRGBA(rect)
	for y := range h {
		for x := range w {
			i, j := x, y
			switch orientation {
			case 2, 3, 7, 8:
				i = w - 1 - x
			}
			switch orientation {
			case 3, 4, 6, 7:
				j = h - 1 - y
			}
			if orientation >= 5 {
				i, j = j, i
			}
			dst.SetRGBA(i, j, src.RGBAAt(x, y))
		}
	}
	return dst
}

// EXIF liegt bei JPEG in APP1, bei PNG und WebP in eigenen Blöcken.
// Große Nutzdaten überspringen, Anzahl und Größe der Metadaten begrenzen.
func imageMetadata(src io.ReaderAt, size int64, mime string) (int, io.Reader) {
	var pos int64
	switch mime {
	case "image/jpeg":
		pos = 2
	case "image/png":
		pos = 8
	case "image/webp":
		pos = 12
	default:
		return 1, nil
	}
	var frame io.Reader
	orientation := 1
	var buf [8]byte
	for n := 0; n < 512 && pos+8 <= size; n++ {
		if _, err := src.ReadAt(buf[:], pos); err != nil {
			break
		}
		var start, length int64
		var exif bool
		switch mime {
		case "image/jpeg":
			if buf[0] != 255 || buf[1] == 0xda || buf[1] == 0xd9 {
				return orientation, nil
			}
			start, length = pos+4, int64(binary.BigEndian.Uint16(buf[2:]))-2
			pos = start + length
			exif = buf[1] == 0xe1
		case "image/png":
			start, length = pos+8, int64(binary.BigEndian.Uint32(buf[:]))
			pos = start + length + 4
			exif = string(buf[4:]) == "eXIf"
		case "image/webp":
			start, length = pos+8, int64(binary.LittleEndian.Uint32(buf[4:]))
			pos = start + length + length%2
			exif = string(buf[:4]) == "EXIF"
			if frame == nil && string(buf[:4]) == "ANMF" && length >= 24 && start+length <= size {
				frame = webpFrame(src, start, length)
			}
		}
		if length < 0 || pos > size {
			break
		}
		if exif && length <= 65536 {
			raw := make([]byte, length)
			if _, err := src.ReadAt(raw, start); err == nil {
				orientation = exifOrientation(bytes.TrimPrefix(raw, []byte("Exif\x00\x00")))
			}
		}
	}
	return orientation, frame
}

// ANMF enthält nach 16 Byte die normalen Bildblöcke. Der VP8X-Kopf
// bindet den Dekoder an die vorab geprüften Abmessungen dieses Frames.
func webpFrame(src io.ReaderAt, start, length int64) io.Reader {
	var frame [24]byte
	if _, err := src.ReadAt(frame[:], start); err != nil {
		return nil
	}
	width := int(binary.LittleEndian.Uint32(frame[6:])&0xffffff) + 1
	height := int(binary.LittleEndian.Uint32(frame[9:])&0xffffff) + 1
	if !thumbSizeOK(width, height) {
		return nil
	}
	head := make([]byte, 30)
	copy(head, "RIFF")
	binary.LittleEndian.PutUint32(head[4:], uint32(length-16+22))
	copy(head[8:], "WEBPVP8X")
	head[16] = 10
	if string(frame[16:20]) == "ALPH" {
		head[20] = 16
	}
	copy(head[24:], frame[6:12])
	return io.MultiReader(bytes.NewReader(head), io.NewSectionReader(src, start+16, length-16))
}

func exifOrientation(b []byte) int {
	if len(b) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(b[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := order.Uint32(b[4:])
	if offset > uint32(len(b)-2) {
		return 1
	}
	b = b[offset:]
	count := int(order.Uint16(b))
	b = b[2:]
	for ; count > 0 && len(b) >= 12; count-- {
		if order.Uint16(b) == 0x112 && order.Uint16(b[2:]) == 3 && order.Uint32(b[4:]) == 1 {
			return int(order.Uint16(b[8:]))
		}
		b = b[12:]
	}
	return 1
}
