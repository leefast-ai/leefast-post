package postkit

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
)

var (
	// ErrDisallowedMediaType indicates dangerous active content like SVG or HTML.
	ErrDisallowedMediaType = errors.New("postkit: disallowed media type (svg/html rejected)")
	// ErrUnsupportedMedia indicates an unrecognized or malformed media container.
	ErrUnsupportedMedia = errors.New("postkit: unsupported or malformed media")
)

// MediaKind classifies a media file as image or video.
type MediaKind string

const (
	MediaKindImage MediaKind = "image"
	MediaKindVideo MediaKind = "video"
)

// MediaInfo describes metadata extracted from media headers without decoding frames.
type MediaInfo struct {
	Kind        MediaKind `json:"kind"`
	Format      string    `json:"format"` // png, jpeg, gif, webp, mp4, mov
	MIMEType    string    `json:"mime_type"`
	SizeBytes   int64     `json:"size_bytes"`
	Width       int       `json:"width,omitempty"`
	Height      int       `json:"height,omitempty"`
	DurationSec float64   `json:"duration_sec,omitempty"`
	Animated    bool      `json:"animated,omitempty"`
	VideoCodec  string    `json:"video_codec,omitempty"`
	AudioCodec  string    `json:"audio_codec,omitempty"`
	Brand       string    `json:"brand,omitempty"`
}

// ComplianceIssue describes a specific platform compatibility problem or warning.
type ComplianceIssue struct {
	Code        string `json:"code"`
	Severity    string `json:"severity"` // "error" or "warning"
	Message     string `json:"message"`
	Remediation string `json:"remediation,omitempty"`
}

// ComplianceReport summarizes media compatibility for a single provider.
type ComplianceReport struct {
	Provider   string            `json:"provider"`
	Compatible bool              `json:"compatible"`
	Issues     []ComplianceIssue `json:"issues,omitempty"`
}

// InspectMediaFile opens path and inspects its headers with bounded RAM usage.
func InspectMediaFile(path string) (MediaInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return MediaInfo{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return MediaInfo{}, err
	}
	if !st.Mode().IsRegular() {
		return MediaInfo{}, fmt.Errorf("%w: not a regular file", ErrUnsupportedMedia)
	}
	return InspectMedia(f, st.Size())
}

// InspectMediaBytes inspects an in-memory media byte slice.
func InspectMediaBytes(data []byte) (MediaInfo, error) {
	return InspectMedia(bytes.NewReader(data), int64(len(data)))
}

// InspectMedia inspects media headers from r of total size bytes.
func InspectMedia(r io.ReaderAt, size int64) (MediaInfo, error) {
	if size < 8 {
		return MediaInfo{}, fmt.Errorf("%w: file too small (%d bytes)", ErrUnsupportedMedia, size)
	}
	headLen := size
	if headLen > 512 {
		headLen = 512
	}
	head := make([]byte, headLen)
	if _, err := r.ReadAt(head, 0); err != nil && !errors.Is(err, io.EOF) {
		return MediaInfo{}, err
	}

	if looksLikeSVGOrHTML(head) {
		return MediaInfo{}, ErrDisallowedMediaType
	}

	switch {
	case len(head) >= 24 && bytes.Equal(head[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return parsePNG(head, size)
	case len(head) >= 2 && head[0] == 0xFF && head[1] == 0xD8:
		return parseJPEG(r, size)
	case len(head) >= 10 && (bytes.Equal(head[:6], []byte("GIF87a")) || bytes.Equal(head[:6], []byte("GIF89a"))):
		return parseGIF(r, head, size)
	case len(head) >= 16 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return parseWebP(head, size)
	case len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")):
		return parseMP4(r, size)
	default:
		return MediaInfo{}, fmt.Errorf("%w: unrecognized file signature", ErrUnsupportedMedia)
	}
}

func looksLikeSVGOrHTML(head []byte) bool {
	trimmed := strings.ToLower(strings.TrimSpace(string(head)))
	if strings.HasPrefix(trimmed, "<svg") ||
		strings.HasPrefix(trimmed, "<!doctype html") ||
		strings.HasPrefix(trimmed, "<html") {
		return true
	}
	if strings.HasPrefix(trimmed, "<?xml") && strings.Contains(trimmed, "<svg") {
		return true
	}
	return false
}

func parsePNG(head []byte, size int64) (MediaInfo, error) {
	if !bytes.Equal(head[12:16], []byte("IHDR")) {
		return MediaInfo{}, fmt.Errorf("%w: missing PNG IHDR", ErrUnsupportedMedia)
	}
	w := int(binary.BigEndian.Uint32(head[16:20]))
	h := int(binary.BigEndian.Uint32(head[20:24]))
	if w <= 0 || h <= 0 {
		return MediaInfo{}, fmt.Errorf("%w: invalid PNG dimensions", ErrUnsupportedMedia)
	}
	return MediaInfo{
		Kind:      MediaKindImage,
		Format:    "png",
		MIMEType:  "image/png",
		SizeBytes: size,
		Width:     w,
		Height:    h,
	}, nil
}

func parseJPEG(r io.ReaderAt, size int64) (MediaInfo, error) {
	// Stream marker segments from offset 2 without loading image entropy data.
	var offset int64 = 2
	buf := make([]byte, 9)
	for iterations := 0; iterations < 4096 && offset+4 <= size; iterations++ {
		if _, err := r.ReadAt(buf[:2], offset); err != nil {
			break
		}
		if buf[0] != 0xFF {
			// Scan forward briefly in case of fill bytes
			offset++
			continue
		}
		// Skip padding 0xFF bytes.
		for buf[1] == 0xFF && offset+2 <= size {
			offset++
			if _, err := r.ReadAt(buf[:2], offset); err != nil {
				return MediaInfo{}, fmt.Errorf("%w: truncated JPEG", ErrUnsupportedMedia)
			}
		}
		marker := buf[1]
		offset += 2

		// Standalone markers (TEM, RST0..RST7, SOI, EOI)
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD9) {
			if marker == 0xD9 {
				break
			}
			continue
		}
		// Start of Scan marks image payload; SOF always precedes SOS.
		if marker == 0xDA {
			break
		}
		if offset+2 > size {
			break
		}
		if _, err := r.ReadAt(buf[:2], offset); err != nil {
			break
		}
		segLen := int64(binary.BigEndian.Uint16(buf[:2]))
		if segLen < 2 || offset+segLen > size {
			break
		}
		if isJPEGSOFMarker(marker) {
			if segLen < 7 || offset+7 > size {
				return MediaInfo{}, fmt.Errorf("%w: truncated JPEG SOF", ErrUnsupportedMedia)
			}
			if _, err := r.ReadAt(buf[:7], offset); err != nil {
				return MediaInfo{}, err
			}
			h := int(binary.BigEndian.Uint16(buf[3:5]))
			w := int(binary.BigEndian.Uint16(buf[5:7]))
			if w <= 0 || h <= 0 {
				return MediaInfo{}, fmt.Errorf("%w: invalid JPEG dimensions", ErrUnsupportedMedia)
			}
			return MediaInfo{
				Kind:      MediaKindImage,
				Format:    "jpeg",
				MIMEType:  "image/jpeg",
				SizeBytes: size,
				Width:     w,
				Height:    h,
			}, nil
		}
		offset += segLen
	}
	return MediaInfo{}, fmt.Errorf("%w: JPEG SOF marker not found", ErrUnsupportedMedia)
}

func isJPEGSOFMarker(m byte) bool {
	switch m {
	case 0xC0, 0xC1, 0xC2, 0xC3, 0xC5, 0xC6, 0xC7, 0xC9, 0xCA, 0xCB, 0xCD, 0xCE, 0xCF:
		return true
	default:
		return false
	}
}

func parseGIF(r io.ReaderAt, head []byte, size int64) (MediaInfo, error) {
	w := int(binary.LittleEndian.Uint16(head[6:8]))
	h := int(binary.LittleEndian.Uint16(head[8:10]))
	if w <= 0 || h <= 0 {
		return MediaInfo{}, fmt.Errorf("%w: invalid GIF dimensions", ErrUnsupportedMedia)
	}
	animated := hasMultipleGIFFrames(r, size)
	return MediaInfo{
		Kind:      MediaKindImage,
		Format:    "gif",
		MIMEType:  "image/gif",
		SizeBytes: size,
		Width:     w,
		Height:    h,
		Animated:  animated,
	}, nil
}

func hasMultipleGIFFrames(r io.ReaderAt, size int64) bool {
	// Cap GIF block scan at 1 MiB to keep header probe strictly bounded.
	limit := size
	if limit > 1<<20 {
		limit = 1 << 20
	}
	buf := make([]byte, limit)
	n, err := r.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	buf = buf[:n]
	if len(buf) < 13 {
		return false
	}
	pos := 13
	packed := buf[10]
	if packed&0x80 != 0 {
		gctEntries := 1 << ((packed & 0x07) + 1)
		pos += 3 * gctEntries
	}
	frames := 0
	for pos < len(buf) {
		b := buf[pos]
		pos++
		switch b {
		case 0x3B: // Trailer
			return frames > 1
		case 0x21: // Extension block
			if pos >= len(buf) {
				return frames > 1
			}
			pos++ // label
			for pos < len(buf) {
				subLen := int(buf[pos])
				pos++
				if subLen == 0 {
					break
				}
				pos += subLen
			}
		case 0x2C: // Image Descriptor
			frames++
			if frames > 1 {
				return true
			}
			if pos+9 > len(buf) {
				return false
			}
			ipacked := buf[pos+8]
			pos += 9
			if ipacked&0x80 != 0 {
				lctEntries := 1 << ((ipacked & 0x07) + 1)
				pos += 3 * lctEntries
			}
			if pos >= len(buf) {
				return false
			}
			pos++ // LZW min code size
			for pos < len(buf) {
				subLen := int(buf[pos])
				pos++
				if subLen == 0 {
					break
				}
				pos += subLen
			}
		default:
			return frames > 1
		}
	}
	return frames > 1
}

func parseWebP(head []byte, size int64) (MediaInfo, error) {
	if len(head) < 30 {
		return MediaInfo{}, fmt.Errorf("%w: truncated WebP header", ErrUnsupportedMedia)
	}
	chunk := string(head[12:16])
	var w, h int
	var animated bool
	switch chunk {
	case "VP8 ":
		// Lossy VP8 bitstream starts at byte 20; frame tag at 20..22, keyframe signature 9d 01 2a at 23..25
		if !bytes.Equal(head[23:26], []byte{0x9d, 0x01, 0x2a}) {
			return MediaInfo{}, fmt.Errorf("%w: invalid WebP VP8 keyframe", ErrUnsupportedMedia)
		}
		w = int(binary.LittleEndian.Uint16(head[26:28]) & 0x3FFF)
		h = int(binary.LittleEndian.Uint16(head[28:30]) & 0x3FFF)
	case "VP8L":
		if head[20] != 0x2F {
			return MediaInfo{}, fmt.Errorf("%w: invalid WebP VP8L signature", ErrUnsupportedMedia)
		}
		bits := binary.LittleEndian.Uint32(head[21:25])
		w = int(bits&0x3FFF) + 1
		h = int((bits>>14)&0x3FFF) + 1
	case "VP8X":
		flags := head[20]
		animated = (flags & 0x02) != 0
		w = int(head[24]) | int(head[25])<<8 | int(head[26])<<16 + 1
		h = int(head[27]) | int(head[28])<<8 | int(head[29])<<16 + 1
	default:
		return MediaInfo{}, fmt.Errorf("%w: unsupported WebP chunk %q", ErrUnsupportedMedia, chunk)
	}
	if w <= 0 || h <= 0 {
		return MediaInfo{}, fmt.Errorf("%w: invalid WebP dimensions", ErrUnsupportedMedia)
	}
	return MediaInfo{
		Kind:      MediaKindImage,
		Format:    "webp",
		MIMEType:  "image/webp",
		SizeBytes: size,
		Width:     w,
		Height:    h,
		Animated:  animated,
	}, nil
}

type mp4Box struct {
	typ     string
	start   int64 // payload start
	end     int64 // box end
	hdrSize int64
}

func readMP4Box(r io.ReaderAt, offset, limit int64) (mp4Box, error) {
	if offset+8 > limit {
		return mp4Box{}, io.EOF
	}
	var hdr [16]byte
	if _, err := r.ReadAt(hdr[:8], offset); err != nil {
		return mp4Box{}, err
	}
	size32 := binary.BigEndian.Uint32(hdr[0:4])
	typ := string(hdr[4:8])
	var boxSize int64
	var hdrSize int64 = 8
	switch size32 {
	case 0:
		boxSize = limit - offset
	case 1:
		if offset+16 > limit {
			return mp4Box{}, fmt.Errorf("%w: truncated extended MP4 box", ErrUnsupportedMedia)
		}
		if _, err := r.ReadAt(hdr[8:16], offset+8); err != nil {
			return mp4Box{}, err
		}
		u64 := binary.BigEndian.Uint64(hdr[8:16])
		if u64 < 16 || u64 > uint64(limit-offset) {
			return mp4Box{}, fmt.Errorf("%w: invalid MP4 extended box size", ErrUnsupportedMedia)
		}
		boxSize = int64(u64)
		hdrSize = 16
	default:
		if int64(size32) < 8 || offset+int64(size32) > limit {
			return mp4Box{}, fmt.Errorf("%w: invalid MP4 box %q size %d", ErrUnsupportedMedia, typ, size32)
		}
		boxSize = int64(size32)
	}
	return mp4Box{
		typ:     typ,
		start:   offset + hdrSize,
		end:     offset + boxSize,
		hdrSize: hdrSize,
	}, nil
}

func parseMP4(r io.ReaderAt, size int64) (MediaInfo, error) {
	info := MediaInfo{
		Kind:      MediaKindVideo,
		Format:    "mp4",
		MIMEType:  "video/mp4",
		SizeBytes: size,
	}

	var sawFtyp bool
	var sawMoov bool
	pos := int64(0)
	for i := 0; i < 256 && pos < size; i++ {
		box, err := readMP4Box(r, pos, size)
		if err != nil {
			break
		}
		switch box.typ {
		case "ftyp":
			sawFtyp = true
			if box.end-box.start >= 4 {
				var b [4]byte
				if _, err := r.ReadAt(b[:], box.start); err == nil {
					brand := string(b[:])
					info.Brand = brand
					if brand == "qt  " {
						info.Format = "mov"
						info.MIMEType = "video/quicktime"
					}
				}
			}
		case "moov":
			sawMoov = true
			parseMP4Moov(r, box.start, box.end, &info, 0)
		}
		pos = box.end
	}

	if !sawFtyp {
		return MediaInfo{}, fmt.Errorf("%w: missing ftyp box", ErrUnsupportedMedia)
	}
	if !sawMoov {
		return info, nil
	}
	return info, nil
}

func parseMP4Moov(r io.ReaderAt, start, end int64, info *MediaInfo, depth int) {
	if depth > 6 {
		return
	}
	pos := start
	for i := 0; i < 128 && pos < end; i++ {
		box, err := readMP4Box(r, pos, end)
		if err != nil {
			return
		}
		switch box.typ {
		case "mvhd":
			parseMVHD(r, box.start, box.end, info)
		case "trak", "mdia", "minf", "stbl":
			parseMP4Moov(r, box.start, box.end, info, depth+1)
		case "tkhd":
			parseTKHD(r, box.start, box.end, info)
		case "stsd":
			parseSTSD(r, box.start, box.end, info)
		}
		pos = box.end
	}
}

func parseMVHD(r io.ReaderAt, start, end int64, info *MediaInfo) {
	if end-start < 20 {
		return
	}
	var buf [32]byte
	n := int(end - start)
	if n > len(buf) {
		n = len(buf)
	}
	if _, err := r.ReadAt(buf[:n], start); err != nil {
		return
	}
	version := buf[0]
	if version == 0 && n >= 20 {
		timescale := binary.BigEndian.Uint32(buf[12:16])
		duration := binary.BigEndian.Uint32(buf[16:20])
		if timescale > 0 && duration > 0 {
			info.DurationSec = math.Round((float64(duration)/float64(timescale))*100) / 100
		}
	} else if version == 1 && n >= 32 {
		timescale := binary.BigEndian.Uint32(buf[20:24])
		duration := binary.BigEndian.Uint64(buf[24:32])
		if timescale > 0 && duration > 0 {
			info.DurationSec = math.Round((float64(duration)/float64(timescale))*100) / 100
		}
	}
}

func parseTKHD(r io.ReaderAt, start, end int64, info *MediaInfo) {
	var buf [96]byte
	n := int(end - start)
	if n > len(buf) {
		n = len(buf)
	}
	if n < 84 {
		return
	}
	if _, err := r.ReadAt(buf[:n], start); err != nil {
		return
	}
	version := buf[0]
	var off int
	if version == 0 {
		off = 76
	} else if version == 1 && n >= 96 {
		off = 88
	} else {
		return
	}
	w := int(binary.BigEndian.Uint32(buf[off:off+4]) >> 16)
	h := int(binary.BigEndian.Uint32(buf[off+4:off+8]) >> 16)
	if w > 0 && h > 0 && info.Width == 0 {
		info.Width = w
		info.Height = h
	}
}

func parseSTSD(r io.ReaderAt, start, end int64, info *MediaInfo) {
	// FullBox header (4 bytes) + entry_count (4 bytes) + first entry [size(4) + fourcc(4)]
	if end-start < 16 {
		return
	}
	var buf [8]byte
	if _, err := r.ReadAt(buf[:], start+8); err != nil {
		return
	}
	fourcc := string(buf[4:8])
	switch fourcc {
	case "avc1", "avc3", "hvc1", "hev1", "vp09", "av01", "mp4v":
		if info.VideoCodec == "" {
			info.VideoCodec = fourcc
		}
	case "mp4a", "opus", "ac-3", "ec-3", "alac":
		if info.AudioCodec == "" {
			info.AudioCodec = fourcc
		}
	}
}

// CheckMediaCompliance checks info against each requested provider's limits.
func CheckMediaCompliance(info MediaInfo, providers []string) []ComplianceReport {
	if len(providers) == 0 {
		providers = []string{"x_byok", "bluesky", "mastodon", "threads", "linkedin_personal", "tiktok"}
	}
	reports := make([]ComplianceReport, 0, len(providers))
	for _, p := range providers {
		reports = append(reports, checkSingleMediaCompliance(info, p))
	}
	return reports
}

func checkSingleMediaCompliance(info MediaInfo, provider string) ComplianceReport {
	norm := NormalizeProvider(provider)
	rule, ok := GetPlatformRule(norm)
	if !ok {
		return ComplianceReport{
			Provider:   norm,
			Compatible: true,
		}
	}

	var issues []ComplianceIssue
	if !rule.SupportsMedia {
		issues = append(issues, ComplianceIssue{
			Code:        "MEDIA_NOT_SUPPORTED",
			Severity:    "error",
			Message:     fmt.Sprintf("%s does not support direct media attachments", rule.DisplayName),
			Remediation: "Remove media attachments or host media externally and link to it",
		})
		return ComplianceReport{Provider: rule.Provider, Compatible: false, Issues: issues}
	}

	if info.Kind == MediaKindImage {
		maxBytes := rule.MaxImageBytes
		if info.Format == "gif" && rule.MaxGIFBytes > 0 {
			maxBytes = rule.MaxGIFBytes
		}
		if maxBytes > 0 && info.SizeBytes > maxBytes {
			issues = append(issues, ComplianceIssue{
				Code:        "IMAGE_TOO_LARGE",
				Severity:    "error",
				Message:     fmt.Sprintf("Image size %d bytes exceeds %s limit of %d bytes", info.SizeBytes, rule.DisplayName, maxBytes),
				Remediation: "Compress or resize the image below the platform limit",
			})
		}
		if norm == "tiktok" && info.Format == "gif" {
			issues = append(issues, ComplianceIssue{
				Code:        "TIKTOK_GIF_UNSUPPORTED",
				Severity:    "error",
				Message:     "TikTok does not accept GIF uploads directly",
				Remediation: "Convert the GIF to an MP4 (H.264) video",
			})
		}
		if (norm == "x_byok" || norm == "x_managed") && info.Format == "webp" && info.Animated {
			issues = append(issues, ComplianceIssue{
				Code:        "X_ANIMATED_WEBP_UNSUPPORTED",
				Severity:    "error",
				Message:     "X does not support animated WebP uploads",
				Remediation: "Convert animated WebP to GIF or MP4",
			})
		}
		if norm == "bluesky" && info.Width > 0 && info.Height > 0 {
			if info.Width > 4096 || info.Height > 4096 {
				issues = append(issues, ComplianceIssue{
					Code:        "BLUESKY_LARGE_DIMENSIONS",
					Severity:    "warning",
					Message:     fmt.Sprintf("Image dimensions %dx%d exceed 4096px and may be downscaled", info.Width, info.Height),
					Remediation: "Resize image to <= 2000px on longest side for optimal quality",
				})
			}
		}
	}

	if info.Kind == MediaKindVideo {
		if rule.MaxVideoBytes > 0 && info.SizeBytes > rule.MaxVideoBytes {
			issues = append(issues, ComplianceIssue{
				Code:        "VIDEO_TOO_LARGE",
				Severity:    "error",
				Message:     fmt.Sprintf("Video size %d bytes exceeds %s limit of %d bytes", info.SizeBytes, rule.DisplayName, rule.MaxVideoBytes),
				Remediation: "Re-encode at a lower bitrate or trim duration",
			})
		}
		if rule.MaxVideoDurationSec > 0 && info.DurationSec > rule.MaxVideoDurationSec {
			issues = append(issues, ComplianceIssue{
				Code:        "VIDEO_TOO_LONG",
				Severity:    "error",
				Message:     fmt.Sprintf("Video duration %.1fs exceeds %s limit of %.0fs", info.DurationSec, rule.DisplayName, rule.MaxVideoDurationSec),
				Remediation: fmt.Sprintf("Trim video to <= %.0fs", rule.MaxVideoDurationSec),
			})
		}
		if info.VideoCodec != "" && info.VideoCodec != "avc1" && info.VideoCodec != "avc3" &&
			(norm == "x_byok" || norm == "x_managed" || norm == "bluesky" || norm == "tiktok" || norm == "threads") {
			issues = append(issues, ComplianceIssue{
				Code:        "VIDEO_CODEC_WARNING",
				Severity:    "warning",
				Message:     fmt.Sprintf("Video codec %q may have lower compatibility than H.264 (avc1) on %s", info.VideoCodec, rule.DisplayName),
				Remediation: "Transcode to H.264 (avc1) + AAC (mp4a) in MP4 container",
			})
		}
		if norm == "tiktok" && info.Width > 0 && info.Height > 0 {
			if info.Width < 360 || info.Height < 360 {
				issues = append(issues, ComplianceIssue{
					Code:        "TIKTOK_MIN_RESOLUTION",
					Severity:    "error",
					Message:     fmt.Sprintf("TikTok requires at least 360x360 resolution (got %dx%d)", info.Width, info.Height),
					Remediation: "Export video at 720x1280 or 1080x1920 (9:16)",
				})
			}
			ratio := float64(info.Width) / float64(info.Height)
			if ratio > 1.05 {
				issues = append(issues, ComplianceIssue{
					Code:        "TIKTOK_ASPECT_WARNING",
					Severity:    "warning",
					Message:     fmt.Sprintf("Video is landscape (%dx%d); TikTok performs best with 9:16 vertical video", info.Width, info.Height),
					Remediation: "Pad or crop video to 9:16 vertical framing",
				})
			}
		}
	}

	compatible := true
	for _, iss := range issues {
		if iss.Severity == "error" {
			compatible = false
			break
		}
	}
	return ComplianceReport{
		Provider:   rule.Provider,
		Compatible: compatible,
		Issues:     issues,
	}
}
