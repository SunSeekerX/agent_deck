package compare

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
)

type audioField struct {
	name, id string
	value    string
}

func audioFields(m AudioMeta) []audioField {
	return []audioField{{"Title", "TIT2", m.Title}, {"Artist", "TPE1", m.Artist}, {"Album", "TALB", m.Album}, {"Album Artist", "TPE2", m.AlbumArtist}, {"Track", "TRCK", m.Track}, {"Year", "TYER", m.Year}, {"Genre", "TCON", m.Genre}, {"Comment", "COMM", m.Comment}}
}

func safeMP3Payload(raw []byte) (int, byte, error) {
	start := 0
	version := byte(3)
	if len(raw) >= 10 && string(raw[:3]) == "ID3" {
		version = raw[3]
		if version != 3 && version != 4 || raw[5] != 0 {
			return 0, 0, errors.New("unsupported ID3 flags or version")
		}
		start = 10 + int(synchsafe32(raw[6:10]))
	}
	if len(raw)-start < 4 || raw[start] != 0xff || raw[start+1]&0xe0 != 0xe0 || raw[start+1]&6 != 2 {
		return 0, 0, errors.New("unrecognized MPEG Layer III payload")
	}
	return start, version, nil
}

func CanUpdateAudio(meta AudioMeta, data []byte) bool {
	if !strings.EqualFold(meta.Format, "mp3") {
		return false
	}
	_, _, err := safeMP3Payload(data)
	return err == nil
}

func encodeSynchsafe(b []byte, v int) {
	for i := 3; i >= 0; i-- {
		b[i] = byte(v & 127)
		v >>= 7
	}
}

func UpdateMP3Tags(original []byte, meta AudioMeta, field string) ([]byte, error) {
	start, version, err := safeMP3Payload(original)
	if err != nil {
		return nil, err
	}
	fields := audioFields(meta)
	selected := map[string]bool{}
	for _, f := range fields {
		if field == "" || field == f.name {
			selected[f.id] = true
			if f.id == "TYER" {
				selected["TDRC"] = true
			}
		}
	}
	if len(selected) == 0 {
		return nil, errors.New("unsupported metadata field")
	}
	var frames bytes.Buffer
	if start > 0 {
		for pos := 10; pos < start; {
			if original[pos] == 0 {
				if len(bytes.Trim(original[pos:start], "\x00")) != 0 {
					return nil, errors.New("invalid ID3 padding")
				}
				break
			}
			if start-pos < 10 {
				return nil, errors.New("incomplete ID3 frame")
			}
			id := string(original[pos : pos+4])
			size := int(binary.BigEndian.Uint32(original[pos+4 : pos+8]))
			if version == 4 {
				size = int(synchsafe32(original[pos+4 : pos+8]))
			}
			if size <= 0 || size > start-pos-10 {
				return nil, errors.New("invalid ID3 frame size")
			}
			end := pos + 10 + size
			keep := !selected[id]
			if id == "COMM" && !keep {
				data := original[pos+10 : end]
				if len(data) < 5 {
					return nil, errors.New("invalid comment frame")
				}
				_, description := commentText(data)
				keep = description != ""
			}
			if keep {
				frames.Write(original[pos:end])
			} else if original[pos+8] != 0 || original[pos+9] != 0 {
				return nil, errors.New("protected ID3 frame")
			}
			pos = end
		}
	}
	for _, f := range fields {
		if !selected[f.id] || f.value == "" {
			continue
		}
		id := f.id
		if version == 4 && id == "TYER" {
			id = "TDRC"
		}
		payload := []byte{1}
		if id == "COMM" {
			payload = append(payload, 'e', 'n', 'g', 0xff, 0xfe, 0, 0)
		}
		payload = append(payload, encodeUTF16(f.value, true)...)
		var header [10]byte
		copy(header[:4], id)
		if version == 4 {
			encodeSynchsafe(header[4:8], len(payload))
		} else {
			binary.BigEndian.PutUint32(header[4:8], uint32(len(payload)))
		}
		frames.Write(header[:])
		frames.Write(payload)
	}
	if frames.Len() > 0x0fffffff {
		return nil, errors.New("ID3 tag too large")
	}
	buf := make([]byte, 10, 10+frames.Len()+len(original)-start)
	copy(buf, "ID3")
	buf[3] = version
	encodeSynchsafe(buf[6:], frames.Len())
	buf = append(buf, frames.Bytes()...)
	buf = append(buf, original[start:]...)
	return buf, nil
}

func commentText(data []byte) (string, string) {
	if len(data) < 5 {
		return "", ""
	}
	enc := data[0]
	rest := data[4:]
	step := 1
	if enc == 1 || enc == 2 {
		step = 2
	}
	for i := 0; i+step <= len(rest); i += step {
		if rest[i] != 0 || step == 2 && rest[i+1] != 0 {
			continue
		}
		desc := decodeID3TextWithEnc(enc, rest[:i])
		return decodeID3TextWithEnc(enc, rest[i+step:]), desc
	}
	return "", ""
}
