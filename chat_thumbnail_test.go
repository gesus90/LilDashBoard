package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPhoto(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1600, 800))
	for y := range 800 {
		for x := range 1600 {
			img.SetRGBA(x, y, color.RGBA{byte(x * 17), byte(y * 51), byte(x * y), 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	// APP1 mit EXIF-Orientierung 6 (90° im Uhrzeigersinn).
	exif := "Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00"
	return "\xff\xd8\xff\xe1\x00" + string(byte(len(exif)+2)) + exif + b.String()[2:]
}

func TestChatThumbnail(t *testing.T) {
	home := t.TempDir()
	d := newDashTest(t, home, true)
	a, b := d.chatBrowser("desk"), d.chatBrowser("mobile")
	f := d.chat.files
	raw := testPhoto(t)
	file := uploadTestFile(a, "photo.jpg", raw)
	path := chatFilePath + "/" + file.ID
	thumb := path + "/thumbnail"
	d.browser("guest").want(401, "GET", thumb, "")
	terminal := d.browser("terminal")
	_, terminal.cookie = enrolled(t, d.auth, false, "guest")
	terminal.want(403, "GET", thumb, "")
	b.want(404, "GET", thumb, "")
	fileRequest(a, 403, "GET", thumb, "", map[string]string{"Origin": "https://other.invalid"})
	fileRequest(a, 403, "GET", thumb, "", map[string]string{"Forwarded": "for=127.0.0.1"})
	a.want(403, "GET", thumb+"?path=x", "")
	h, body := fileRequest(a, 200, "GET", thumb, "", nil)
	if h.Get("Content-Type") != "image/jpeg" || h.Get("Cache-Control") != "private, no-cache" || h.Get("ETag") == "" || len(body) > thumbBytes || len(body) >= len(raw) {
		t.Fatal(h, len(body))
	}
	cfg, err := jpeg.DecodeConfig(strings.NewReader(body))
	if err != nil || cfg.Height > 640 || cfg.Width*2 != cfg.Height {
		t.Fatal(cfg, err)
	}
	check := map[string]string{"If-None-Match": h.Get("ETag")}
	fileRequest(a, 304, "GET", thumb, "", check)
	fileRequest(b, 404, "GET", thumb, "", check)
	cache := filepath.Join(f.dir, "draft", file.ID, thumbName)
	if fi, err := os.Stat(cache); err != nil || fi.Mode().Perm() != 0600 || readString(cache) != body {
		t.Fatal("missing private cache", err)
	}
	cmd := chatCommand{Files: []string{file.ID}}
	if err := f.prepare(&cmd, a.id(), chatModel{input: inputTypes{Image: true}}); err != nil || string(cmd.inputs[0].data) != raw {
		t.Fatal("changed input", err)
	}
	if err := f.commit(&cmd, "ses_a"); err != nil {
		t.Fatal(err)
	}
	if err := f.fork("ses_a", "ses_b"); err != nil {
		t.Fatal(err)
	}
	if err := f.remove("ses_a"); err != nil {
		t.Fatal(err)
	}
	cache = filepath.Join(f.dir, cmd.inputs[0].Folder, file.ID, thumbName)
	if readString(cache) != body {
		t.Fatal("lost cache on send or fork")
	}
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	d.close()
	d = newDashTest(t, home, true)
	b.base = d.server.URL
	if b.want(200, "GET", thumb, "") != body || readString(cache) != body {
		t.Fatal("old attachment")
	}
	for _, mode := range []string{"preview", "download"} {
		if b.want(200, "GET", path+"/"+mode, "") != raw {
			t.Fatal("original changed")
		}
	}
	if err := d.chat.files.remove("ses_b"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("cache survived last session")
	}
	fileRequest(b, 404, "GET", thumb, "", check)
}

func TestThumbnailFormats(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1100, 700))
	img.SetNRGBA(1, 1, color.NRGBA{255, 0, 127, 99})
	var p, g bytes.Buffer
	if err := png.Encode(&p, img); err != nil {
		t.Fatal(err)
	}
	pal := image.NewPaletted(image.Rect(0, 0, 11, 7), color.Palette{color.Transparent, color.White})
	if err := gif.EncodeAll(&g, &gif.GIF{Image: []*image.Paletted{pal, pal}, Delay: []int{1, 1}}); err != nil {
		t.Fatal(err)
	}
	// Zwei kleine selbst erzeugte WebP-Testbilder mit teilweise transparentem Grün.
	for _, raw := range []string{"UklGRh4AAABXRUJQVlA4TBEAAAAvCoABEAfQzXq0pGqBiOh/AAA=", "UklGRoYAAABXRUJQVlA4WAoAAAASAAAACgAABgAAQU5JTQYAAAAAAAAAAABBTk1GKgAAAAAAAAAAAAoAAAYAAGQAAAJWUDhMEQAAAC8KgAEQB9DNerSkaoGI6H8AAEFOTUYoAAAAAAAAAAAACgAABgAAZAAAAFZQOEwPAAAALwqAAQAHEP2P/gciov8BAA=="} {
		data, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			t.Fatal(err)
		}
		out := makeThumbnail(bytes.NewReader(data), int64(len(data)), "image/webp")
		thumb, err := png.Decode(bytes.NewReader(out))
		if err != nil || thumb.Bounds() != pal.Rect {
			t.Fatal(err)
		}
		_, _, _, a := thumb.At(0, 0).RGBA()
		if a != 106*257 {
			t.Fatal(a)
		}
	}
	for mime, data := range map[string][]byte{"image/png": p.Bytes(), "image/gif": g.Bytes()} {
		out := makeThumbnail(bytes.NewReader(data), int64(len(data)), mime)
		thumb, err := png.Decode(bytes.NewReader(out))
		if err != nil || thumb.Bounds().Dx() != map[string]int{"image/png": 640, "image/gif": 11}[mime] {
			t.Fatal(err)
		}
		_, _, _, a := thumb.At(4, 4).RGBA()
		if a != 0 {
			t.Fatal("alpha lost")
		}
	}
}

func TestThumbnailOrientation(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	for i := range 6 {
		img.SetRGBA(i%3, i/3, color.RGBA{R: byte('a' + i), A: 255})
	}
	for i, want := range []string{"abcdef", "cbafed", "fedcba", "defabc", "adbecf", "daebfc", "fcebda", "cfbead"} {
		out := orientThumbnail(img, i+1)
		var got string
		for j := 0; j < len(out.Pix); j += 4 {
			got += string(out.Pix[j])
		}
		if got != want {
			t.Fatal(i+1, got, want)
		}
	}
	b := []byte("MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x08\x00\x00")
	if exifOrientation(b) != 8 {
		t.Fatal("big endian")
	}
	binary.BigEndian.PutUint32(b[4:], 0xffffffff)
	if exifOrientation(b) != 1 {
		t.Fatal("out of bounds")
	}
}

func TestThumbnailLimits(t *testing.T) {
	d := newDashTest(t, t.TempDir(), true)
	b := d.chatBrowser("desk")
	for _, name := range []string{"page.html", "pic.svg", "file.bin"} {
		f := uploadTestFile(b, name, "<svg/>")
		b.want(404, "GET", chatFilePath+"/"+f.ID+"/thumbnail", "")
	}
	for _, data := range []string{"GIF89a\xff\xff\xff\xff\x00\x00\x00", "\xff\xd8\xffbroken"} {
		f := uploadTestFile(b, "bad.jpg", data)
		path := chatFilePath + "/" + f.ID
		b.want(204, "GET", path+"/thumbnail", "")
		if b.want(200, "GET", path+"/download", "") != data {
			t.Fatal("fallback")
		}
	}
	if thumbSizeOK(6000, 4001) || thumbSizeOK(1, 0) || thumbSizeOK(1000000000, 1) || !thumbSizeOK(6000, 4000) {
		t.Fatal("pixel limit")
	}
	f := d.chat.files
	a := uploadTestFile(b, "draft.jpg", testPhoto(t))
	saved := f.lookup(a.ID, b.id())
	file, err := regularFile(f.dir, saved.path())
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, _ := file.Stat()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	thumbSlot <- struct{}{}
	got := f.thumbnail(ctx, saved, file, info)
	<-thumbSlot
	if got != nil {
		t.Fatal("canceled job")
	}
	path := chatFilePath + "/" + a.ID
	b.want(200, "GET", path+"/thumbnail", "")
	if err := os.Remove(filepath.Join(f.dir, saved.path())); err != nil {
		t.Fatal(err)
	}
	b.want(404, "GET", path+"/thumbnail", "")
	b.want(204, "DELETE", path, "")
	if _, err := os.Stat(filepath.Join(f.dir, "draft", a.ID, thumbName)); !os.IsNotExist(err) {
		t.Fatal("draft cache survived deletion")
	}
}

func TestChatPlaybackRange(t *testing.T) {
	d := newDashTest(t, t.TempDir(), true)
	b := d.chatBrowser("desk")
	for name, data := range map[string]string{"video.webm": "\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01\x42\xf7\x81\x01\x42\xf2\x81\x04\x42\xf3\x81\x08\x42\x82\x84webm", "sound.wav": "RIFF\x00\x00\x00\x00WAVEdata"} {
		file := uploadTestFile(b, name, data)
		h, raw := fileRequest(b, http.StatusPartialContent, "GET", chatFilePath+"/"+file.ID+"/preview", "", map[string]string{"Range": "bytes=2-6"})
		if h.Get("Accept-Ranges") != "bytes" || !strings.HasPrefix(h.Get("Content-Range"), "bytes 2-6/") || !strings.HasPrefix(h.Get("Content-Disposition"), "inline") || raw != data[2:7] {
			t.Fatal(h)
		}
	}
}

func TestChatReplyThumbnail(t *testing.T) {
	d := newDashTest(t, t.TempDir(), true)
	b := d.chatBrowser("mobile")
	f := d.chat.files
	c := chatSession{files: f}
	msg := newMessage("assistant")
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewNRGBA(image.Rect(0, 0, 800, 400))); err != nil {
		t.Fatal(err)
	}
	msg.Parts = []chatPart{mediaPart("chart.png", "image/png", base64.StdEncoding.EncodeToString(original.Bytes()))}
	list := []chatMessage{msg}
	c.attachments("ses_reply", list)
	if len(list[0].Files) != 1 {
		t.Fatal("missing reply image")
	}
	a := f.lookup(list[0].Files[0].ID, b.id())
	cache := filepath.Join(f.dir, a.Folder, a.ID, thumbName)
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("eager preview")
	}
	// Ein verlinkter Cache darf weder gelesen noch überschrieben werden.
	target := filepath.Join(t.TempDir(), "other.png")
	putFile(t, target, original.String())
	if err := os.Symlink(target, cache); err != nil {
		t.Fatal(err)
	}
	path := chatFilePath + "/" + a.ID
	body := b.want(200, "GET", path+"/thumbnail", "")
	cfg, err := png.DecodeConfig(strings.NewReader(body))
	if err != nil || cfg.Width != 640 || cfg.Height != 320 || readString(cache) != body || readString(target) != original.String() {
		t.Fatal(cfg, err)
	}
	if b.want(200, "GET", path+"/download", "") != original.String() {
		t.Fatal("changed reply")
	}
}
