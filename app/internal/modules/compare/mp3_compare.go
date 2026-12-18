package compare

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"sort"
	"strings"
)

// AudioMeta represents normalized audio tags and stream properties (BC MP3 Compare + FLAC/WAV/M4A).
type AudioMeta struct {
	Format       string            `json:"format"`
	Title        string            `json:"title"`
	Artist       string            `json:"artist"`
	Album        string            `json:"album"`
	AlbumArtist  string            `json:"albumArtist"`
	Track        string            `json:"track"`
	Year         string            `json:"year"`
	Genre        string            `json:"genre"`
	Comment      string            `json:"comment"`
	BitrateKbps  int               `json:"bitrateKbps"`
	SampleRateHz int               `json:"sampleRateHz"`
	Channels     int               `json:"channels"`
	DurationSec  float64           `json:"durationSec"`
	AudioBytes   int64             `json:"audioBytes"`
	AudioCRC32   string            `json:"audioCrc32"`
	AudioSHA256  string            `json:"audioSha256"`
	ExtraTags    map[string]string `json:"extraTags,omitempty"`
}

// StructuredRow represents a single aligned key-value comparison row for MP3 / Version / Registry views.
type StructuredRow struct {
	leftReg, rightReg *RegistryValue
	Group             string     `json:"group"`
	Key               string     `json:"key"`
	ValueTyp          string     `json:"valueType,omitempty"`
	Left              string     `json:"left"`
	Right             string     `json:"right"`
	Status            DiffStatus `json:"status"`
	Editable          bool       `json:"editable,omitempty"`
}

// StructuredCompareResult is the unified structured key-value diff representation.
type StructuredCompareResult struct {
	Kind       SessionKind     `json:"kind"`
	LeftLabel  string          `json:"leftLabel"`
	RightLabel string          `json:"rightLabel"`
	Rows       []StructuredRow `json:"rows"`
	SameCount  int             `json:"sameCount"`
	DiffCount  int             `json:"diffCount"`
	LeftOnly   int             `json:"leftOnly"`
	RightOnly  int             `json:"rightOnly"`
}

// ParseAudioMetaBytes extracts audio metadata and hashes the pure audio payload (excluding tags).
func ParseAudioMetaBytes(filename string, raw []byte) AudioMeta {
	meta := AudioMeta{
		Format:    strings.TrimPrefix(strings.ToUpper(filepath.Ext(filename)), "."),
		ExtraTags: map[string]string{},
	}
	if len(raw) == 0 {
		return meta
	}
	switch {
	case len(raw) >= 4 && string(raw[:4]) == "fLaC":
		meta.Format = "FLAC"
		parseFLACMeta(raw, &meta)
	case len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WAVE":
		meta.Format = "WAV"
		parseWAVMeta(raw, &meta)
	case len(raw) >= 12 && string(raw[4:8]) == "ftyp":
		meta.Format = "M4A/MP4"
		parseMP4Meta(raw, &meta)
	default:
		if meta.Format == "" {
			meta.Format = "MP3"
		}
		parseMP3Meta(raw, &meta)
	}
	return meta
}

func parseMP3Meta(raw []byte, meta *AudioMeta) {
	audioStart := 0
	audioEnd := len(raw)

	// Parse ID3v2 header if present at start.
	if len(raw) >= 10 && string(raw[:3]) == "ID3" {
		verMajor := raw[3]
		tagSize := int(synchsafe32(raw[6:10]))
		end := min(len(raw), 10+tagSize)
		audioStart = end
		parseID3v2Frames(raw[10:end], verMajor, meta)
	}
	// Parse ID3v1 footer if present at end.
	if len(raw) >= 128 && string(raw[len(raw)-128:len(raw)-125]) == "TAG" {
		audioEnd = max(audioStart, len(raw)-128)
		v1 := raw[len(raw)-128:]
		if meta.Title == "" {
			meta.Title = trimNullSpace(v1[3:33])
		}
		if meta.Artist == "" {
			meta.Artist = trimNullSpace(v1[33:63])
		}
		if meta.Album == "" {
			meta.Album = trimNullSpace(v1[63:93])
		}
		if meta.Year == "" {
			meta.Year = trimNullSpace(v1[93:97])
		}
		if meta.Comment == "" {
			meta.Comment = trimNullSpace(v1[97:125])
		}
		if meta.Track == "" && v1[125] == 0 && v1[126] != 0 {
			meta.Track = fmt.Sprintf("%d", v1[126])
		}
		if meta.Genre == "" && v1[127] != 255 {
			meta.Genre = fmt.Sprintf("#%d", v1[127])
		}
	}

	// Scan for first MPEG audio sync frame header for bitrate / sample rate / channels.
	if audioEnd > audioStart {
		payload := raw[audioStart:audioEnd]
		meta.AudioBytes = int64(len(payload))
		c32 := crc32.ChecksumIEEE(payload)
		s256 := sha256.Sum256(payload)
		meta.AudioCRC32 = fmt.Sprintf("%08X", c32)
		meta.AudioSHA256 = strings.ToUpper(hex.EncodeToString(s256[:8]))
		parseFirstMPEGFrame(payload, meta)
		if meta.BitrateKbps > 0 {
			meta.DurationSec = float64(len(payload)*8) / float64(meta.BitrateKbps*1000)
		}
	}
}

func synchsafe32(b []byte) uint32 {
	return (uint32(b[0]&0x7f) << 21) | (uint32(b[1]&0x7f) << 14) | (uint32(b[2]&0x7f) << 7) | uint32(b[3]&0x7f)
}

func parseID3v2Frames(body []byte, verMajor byte, meta *AudioMeta) {
	pos := 0
	for pos < len(body) {
		if body[pos] == 0 {
			break
		}
		if verMajor == 2 {
			if pos+6 > len(body) {
				break
			}
			id := string(body[pos : pos+3])
			sz := int(body[pos+3])<<16 | int(body[pos+4])<<8 | int(body[pos+5])
			pos += 6
			if sz <= 0 || pos+sz > len(body) {
				break
			}
			val := decodeID3Text(body[pos : pos+sz])
			assignID3Field(id, val, meta)
			pos += sz
		} else {
			if pos+10 > len(body) {
				break
			}
			id := string(body[pos : pos+4])
			var sz int
			if verMajor >= 4 {
				sz = int(synchsafe32(body[pos+4 : pos+8]))
			} else {
				sz = int(binary.BigEndian.Uint32(body[pos+4 : pos+8]))
			}
			pos += 10
			if sz <= 0 || pos+sz > len(body) {
				break
			}
			frameData := body[pos : pos+sz]
			if id == "COMM" && len(frameData) > 4 {
				if val, desc := commentText(frameData); desc == "" {
					meta.Comment = val
				}
			} else if strings.HasPrefix(id, "T") {
				assignID3Field(id, decodeID3Text(frameData), meta)
			}
			pos += sz
		}
	}
}

func assignID3Field(id, val string, meta *AudioMeta) {
	val = strings.TrimSpace(val)
	switch id {
	case "TIT2", "TT2":
		meta.Title = val
	case "TPE1", "TP1":
		meta.Artist = val
	case "TALB", "TAL":
		meta.Album = val
	case "TPE2", "TP2":
		meta.AlbumArtist = val
	case "TRCK", "TRK":
		meta.Track = val
	case "TYER", "TDRC", "TYE":
		meta.Year = val
	case "TCON", "TCO":
		meta.Genre = val
	default:
		if id != "" && val != "" {
			meta.ExtraTags[id] = val
		}
	}
}

func decodeID3Text(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	return decodeID3TextWithEnc(data[0], data[1:])
}

func decodeID3TextWithEnc(enc byte, payload []byte) string {
	switch enc {
	case 1: // UTF-16 with BOM
		s, _ := DecodeTextWithEncoding(payload, "auto")
		return strings.TrimRight(s, "\x00")
	case 2: // UTF-16BE
		return strings.TrimRight(decodeUTF16(payload, false), "\x00")
	case 3: // UTF-8
		return strings.TrimRight(string(payload), "\x00")
	default: // ISO-8859-1
		s, _ := DecodeTextWithEncoding(payload, "iso-8859-1")
		return strings.TrimRight(s, "\x00")
	}
}

func parseFirstMPEGFrame(payload []byte, meta *AudioMeta) {
	bitratesV1L3 := [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	sampleRatesV1 := [4]int{44100, 48000, 32000, 0}
	limit := min(len(payload)-4, 8192)
	for i := 0; i < limit; i++ {
		if payload[i] == 0xFF && (payload[i+1]&0xE0) == 0xE0 {
			verBits := (payload[i+1] >> 3) & 0x03
			layerBits := (payload[i+1] >> 1) & 0x03
			brIdx := (payload[i+2] >> 4) & 0x0F
			srIdx := (payload[i+2] >> 2) & 0x03
			chMode := (payload[i+3] >> 6) & 0x03
			if verBits == 3 && layerBits == 1 && brIdx > 0 && brIdx < 15 && srIdx < 3 {
				meta.BitrateKbps = bitratesV1L3[brIdx]
				meta.SampleRateHz = sampleRatesV1[srIdx]
				if chMode == 3 {
					meta.Channels = 1
				} else {
					meta.Channels = 2
				}
				return
			}
		}
	}
}

func parseFLACMeta(raw []byte, meta *AudioMeta) {
	pos := 4
	for pos+4 <= len(raw) {
		hdr := raw[pos]
		isLast := (hdr & 0x80) != 0
		blockType := hdr & 0x7F
		blockLen := int(raw[pos+1])<<16 | int(raw[pos+2])<<8 | int(raw[pos+3])
		pos += 4
		if pos+blockLen > len(raw) {
			break
		}
		block := raw[pos : pos+blockLen]
		pos += blockLen
		switch blockType {
		case 0: // STREAMINFO
			if len(block) >= 18 {
				sr := (int(block[10]) << 12) | (int(block[11]) << 4) | (int(block[12]) >> 4)
				ch := ((int(block[12]) >> 1) & 0x07) + 1
				totalSamples := (uint64(block[13]&0x0F) << 32) | uint64(binary.BigEndian.Uint32(block[14:18]))
				meta.SampleRateHz = sr
				meta.Channels = ch
				if sr > 0 && totalSamples > 0 {
					meta.DurationSec = float64(totalSamples) / float64(sr)
				}
			}
		case 4: // VORBIS_COMMENT
			if len(block) >= 8 {
				vLen := int(binary.LittleEndian.Uint32(block[0:4]))
				off := 4 + vLen
				if off+4 <= len(block) {
					cnt := int(binary.LittleEndian.Uint32(block[off : off+4]))
					off += 4
					for i := 0; i < cnt && off+4 <= len(block); i++ {
						clen := int(binary.LittleEndian.Uint32(block[off : off+4]))
						off += 4
						if off+clen > len(block) {
							break
						}
						kv := string(block[off : off+clen])
						off += clen
						if eq := strings.IndexByte(kv, '='); eq > 0 {
							k := strings.ToUpper(strings.TrimSpace(kv[:eq]))
							v := strings.TrimSpace(kv[eq+1:])
							switch k {
							case "TITLE":
								meta.Title = v
							case "ARTIST":
								meta.Artist = v
							case "ALBUM":
								meta.Album = v
							case "ALBUMARTIST":
								meta.AlbumArtist = v
							case "TRACKNUMBER":
								meta.Track = v
							case "DATE", "YEAR":
								meta.Year = v
							case "GENRE":
								meta.Genre = v
							case "COMMENT", "DESCRIPTION":
								meta.Comment = v
							default:
								meta.ExtraTags[k] = v
							}
						}
					}
				}
			}
		}
		if isLast {
			break
		}
	}
	if pos < len(raw) {
		payload := raw[pos:]
		meta.AudioBytes = int64(len(payload))
		meta.AudioCRC32 = fmt.Sprintf("%08X", crc32.ChecksumIEEE(payload))
		s256 := sha256.Sum256(payload)
		meta.AudioSHA256 = strings.ToUpper(hex.EncodeToString(s256[:8]))
		if meta.DurationSec > 0 {
			meta.BitrateKbps = int(float64(len(payload)*8) / (meta.DurationSec * 1000))
		}
	}
}

func parseWAVMeta(raw []byte, meta *AudioMeta) {
	pos := 12
	var byteRate uint32
	for pos+8 <= len(raw) {
		chunkID := string(raw[pos : pos+4])
		chunkSz := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		pos += 8
		if chunkSz < 0 || pos+chunkSz > len(raw) {
			break
		}
		data := raw[pos : pos+chunkSz]
		switch chunkID {
		case "fmt ":
			if len(data) >= 16 {
				meta.Channels = int(binary.LittleEndian.Uint16(data[2:4]))
				meta.SampleRateHz = int(binary.LittleEndian.Uint32(data[4:8]))
				byteRate = binary.LittleEndian.Uint32(data[8:12])
				if byteRate > 0 {
					meta.BitrateKbps = int(byteRate * 8 / 1000)
				}
			}
		case "data":
			meta.AudioBytes = int64(len(data))
			meta.AudioCRC32 = fmt.Sprintf("%08X", crc32.ChecksumIEEE(data))
			s256 := sha256.Sum256(data)
			meta.AudioSHA256 = strings.ToUpper(hex.EncodeToString(s256[:8]))
			if byteRate > 0 {
				meta.DurationSec = float64(len(data)) / float64(byteRate)
			}
		case "LIST":
			if len(data) >= 4 && string(data[:4]) == "INFO" {
				ip := 4
				for ip+8 <= len(data) {
					k := string(data[ip : ip+4])
					sz := int(binary.LittleEndian.Uint32(data[ip+4 : ip+8]))
					ip += 8
					if ip+sz > len(data) {
						break
					}
					v := trimNullSpace(data[ip : ip+sz])
					switch k {
					case "INAM":
						meta.Title = v
					case "IART":
						meta.Artist = v
					case "IPRD":
						meta.Album = v
					case "ICRD":
						meta.Year = v
					case "IGNR":
						meta.Genre = v
					case "ICMT":
						meta.Comment = v
					}
					ip += sz + (sz % 2)
				}
			}
		}
		pos += chunkSz + (chunkSz % 2)
	}
}

func parseMP4Meta(raw []byte, meta *AudioMeta) {
	meta.AudioBytes = int64(len(raw))
	meta.AudioCRC32 = fmt.Sprintf("%08X", crc32.ChecksumIEEE(raw))
	s256 := sha256.Sum256(raw)
	meta.AudioSHA256 = strings.ToUpper(hex.EncodeToString(s256[:8]))
}

func trimNullSpace(b []byte) string {
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
}

// WriteMP3ID3v23 rewrites/prepends an ID3v2.3 UTF-8/UTF-16 tag header preserving the raw MPEG audio payload intact.
func WriteMP3ID3v23(original []byte, meta AudioMeta) []byte {
	updated, err := UpdateMP3Tags(original, meta, "")
	if err != nil {
		return append([]byte(nil), original...)
	}
	return updated
}

// CompareAudioMeta builds a structured key-value comparison of two AudioMeta structs.
func CompareAudioMeta(leftLabel, rightLabel string, l, r AudioMeta) *StructuredCompareResult {
	rows := []StructuredRow{
		makeStructRow("Tags", "Title", l.Title, r.Title, true),
		makeStructRow("Tags", "Artist", l.Artist, r.Artist, true),
		makeStructRow("Tags", "Album", l.Album, r.Album, true),
		makeStructRow("Tags", "Album Artist", l.AlbumArtist, r.AlbumArtist, true),
		makeStructRow("Tags", "Track", l.Track, r.Track, true),
		makeStructRow("Tags", "Year", l.Year, r.Year, true),
		makeStructRow("Tags", "Genre", l.Genre, r.Genre, true),
		makeStructRow("Tags", "Comment", l.Comment, r.Comment, true),
		makeStructRow("Stream", "Format", l.Format, r.Format, false),
		makeStructRow("Stream", "Bitrate", formatKbps(l.BitrateKbps), formatKbps(r.BitrateKbps), false),
		makeStructRow("Stream", "Sample Rate", formatHz(l.SampleRateHz), formatHz(r.SampleRateHz), false),
		makeStructRow("Stream", "Channels", formatIntNonZero(l.Channels), formatIntNonZero(r.Channels), false),
		makeStructRow("Stream", "Duration", formatAudioDuration(l.DurationSec), formatAudioDuration(r.DurationSec), false),
		makeStructRow("Payload", "Audio Bytes", fmt.Sprintf("%d", l.AudioBytes), fmt.Sprintf("%d", r.AudioBytes), false),
		makeStructRow("Payload", "Audio CRC32", l.AudioCRC32, r.AudioCRC32, false),
		makeStructRow("Payload", "Audio SHA256 (prefix)", l.AudioSHA256, r.AudioSHA256, false),
	}
	extraKeys := map[string]bool{}
	for k := range l.ExtraTags {
		extraKeys[k] = true
	}
	for k := range r.ExtraTags {
		extraKeys[k] = true
	}
	var sortedExtra []string
	for k := range extraKeys {
		sortedExtra = append(sortedExtra, k)
	}
	sort.Strings(sortedExtra)
	for _, k := range sortedExtra {
		rows = append(rows, makeStructRow("Extra Tags", k, l.ExtraTags[k], r.ExtraTags[k], false))
	}
	return finalizeStructuredResult(SessionMP3, leftLabel, rightLabel, rows)
}

func formatKbps(v int) string {
	if v <= 0 {
		return ""
	}
	return fmt.Sprintf("%d kbps", v)
}

func formatHz(v int) string {
	if v <= 0 {
		return ""
	}
	return fmt.Sprintf("%d Hz", v)
}

func formatIntNonZero(v int) string {
	if v <= 0 {
		return ""
	}
	return fmt.Sprintf("%d", v)
}

func formatAudioDuration(sec float64) string {
	if sec <= 0 {
		return ""
	}
	total := int(sec + 0.5)
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

func makeStructRow(group, key, lv, rv string, editable bool) StructuredRow {
	var st DiffStatus
	switch {
	case lv == rv:
		st = StatusSame
	case lv != "" && rv == "":
		st = StatusLeftOnly
	case lv == "" && rv != "":
		st = StatusRightOnly
	default:
		st = StatusDiff
	}
	return StructuredRow{Group: group, Key: key, Left: lv, Right: rv, Status: st, Editable: editable}
}

func finalizeStructuredResult(kind SessionKind, leftLabel, rightLabel string, rows []StructuredRow) *StructuredCompareResult {
	res := &StructuredCompareResult{
		Kind:       kind,
		LeftLabel:  leftLabel,
		RightLabel: rightLabel,
		Rows:       rows,
	}
	for _, r := range rows {
		switch r.Status {
		case StatusSame:
			res.SameCount++
		case StatusLeftOnly:
			res.LeftOnly++
		case StatusRightOnly:
			res.RightOnly++
		default:
			res.DiffCount++
		}
	}
	return res
}
