package postkit

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func buildMinimalPNG(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	_ = binary.Write(&buf, binary.BigEndian, uint32(13))
	buf.WriteString("IHDR")
	_ = binary.Write(&buf, binary.BigEndian, w)
	_ = binary.Write(&buf, binary.BigEndian, h)
	buf.Write([]byte{8, 2, 0, 0, 0})
	buf.Write([]byte{0, 0, 0, 0}) // CRC placeholder
	return buf.Bytes()
}

func buildMinimalJPEG(w, h uint16) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xD8})       // SOI
	buf.Write([]byte{0xFF, 0xE0, 0, 4}) // APP0 len=4
	buf.Write([]byte{0, 0})
	buf.Write([]byte{0xFF, 0xC0}) // SOF0
	_ = binary.Write(&buf, binary.BigEndian, uint16(11))
	buf.WriteByte(8)
	_ = binary.Write(&buf, binary.BigEndian, h)
	_ = binary.Write(&buf, binary.BigEndian, w)
	buf.WriteByte(3)
	buf.Write([]byte{1, 0x11, 0, 2, 0x11, 0, 3, 0x11, 0})
	buf.Write([]byte{0xFF, 0xD9}) // EOI
	return buf.Bytes()
}

func makeBox(typ string, payload []byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, uint32(8+len(payload)))
	buf.WriteString(typ)
	buf.Write(payload)
	return buf.Bytes()
}

func buildMinimalMP4(w, h uint16, timescale, duration uint32, codec string) []byte {
	// ftyp
	ftyp := makeBox("ftyp", []byte("isom\x00\x00\x02\x00isommp41"))

	// mvhd v0
	mvhdPayload := make([]byte, 100)
	binary.BigEndian.PutUint32(mvhdPayload[12:16], timescale)
	binary.BigEndian.PutUint32(mvhdPayload[16:20], duration)
	mvhd := makeBox("mvhd", mvhdPayload)

	// tkhd v0 (84 bytes payload)
	tkhdPayload := make([]byte, 84)
	binary.BigEndian.PutUint32(tkhdPayload[76:80], uint32(w)<<16)
	binary.BigEndian.PutUint32(tkhdPayload[80:84], uint32(h)<<16)
	tkhd := makeBox("tkhd", tkhdPayload)

	// stsd with 1 entry
	var stsdPayload bytes.Buffer
	stsdPayload.Write([]byte{0, 0, 0, 0})                       // version+flags
	_ = binary.Write(&stsdPayload, binary.BigEndian, uint32(1)) // entry count
	_ = binary.Write(&stsdPayload, binary.BigEndian, uint32(16))
	stsdPayload.WriteString(codec)
	stsdPayload.Write(make([]byte, 8))
	stsd := makeBox("stsd", stsdPayload.Bytes())

	stbl := makeBox("stbl", stsd)
	minf := makeBox("minf", stbl)
	mdia := makeBox("mdia", minf)
	trak := makeBox("trak", append(tkhd, mdia...))
	moov := makeBox("moov", append(mvhd, trak...))

	return append(ftyp, moov...)
}

func TestInspectMediaFormatsAndRejections(t *testing.T) {
	pngInfo, err := InspectMediaBytes(buildMinimalPNG(1200, 630))
	if err != nil {
		t.Fatalf("PNG inspect failed: %v", err)
	}
	if pngInfo.Format != "png" || pngInfo.Width != 1200 || pngInfo.Height != 630 {
		t.Fatalf("unexpected PNG info: %+v", pngInfo)
	}

	jpgInfo, err := InspectMediaBytes(buildMinimalJPEG(1080, 1350))
	if err != nil {
		t.Fatalf("JPEG inspect failed: %v", err)
	}
	if jpgInfo.Format != "jpeg" || jpgInfo.Width != 1080 || jpgInfo.Height != 1350 {
		t.Fatalf("unexpected JPEG info: %+v", jpgInfo)
	}

	mp4Info, err := InspectMediaBytes(buildMinimalMP4(1080, 1920, 1000, 45500, "avc1"))
	if err != nil {
		t.Fatalf("MP4 inspect failed: %v", err)
	}
	if mp4Info.Format != "mp4" || mp4Info.Width != 1080 || mp4Info.Height != 1920 || mp4Info.DurationSec != 45.5 || mp4Info.VideoCodec != "avc1" {
		t.Fatalf("unexpected MP4 info: %+v", mp4Info)
	}

	// Reject SVG and HTML
	if _, err := InspectMediaBytes([]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)); !errors.Is(err, ErrDisallowedMediaType) {
		t.Fatalf("expected ErrDisallowedMediaType for SVG, got %v", err)
	}
	if _, err := InspectMediaBytes([]byte(`<!DOCTYPE html><html></html>`)); !errors.Is(err, ErrDisallowedMediaType) {
		t.Fatalf("expected ErrDisallowedMediaType for HTML, got %v", err)
	}
}

func TestCheckMediaCompliance(t *testing.T) {
	tooLongVideo := MediaInfo{
		Kind:        MediaKindVideo,
		Format:      "mp4",
		MIMEType:    "video/mp4",
		SizeBytes:   10 << 20,
		Width:       1080,
		Height:      1920,
		DurationSec: 90,
		VideoCodec:  "avc1",
	}
	reports := CheckMediaCompliance(tooLongVideo, []string{"bluesky", "tiktok"})
	if len(reports) != 2 {
		t.Fatalf("expected 2 reports, got %d", len(reports))
	}
	if reports[0].Compatible {
		t.Fatalf("expected bluesky incompatible for 90s video (limit 60s)")
	}
	if !reports[1].Compatible {
		t.Fatalf("expected tiktok compatible for 90s 1080x1920 H.264 video, got issues: %+v", reports[1].Issues)
	}
}
