package check

import (
	"context"
	"encoding/binary"
	"errors"
	"time"

	"gopkg.in/vansante/go-ffprobe.v2"
)

// quicktimeLeadAtoms are the atom types a QuickTime (.mov) file can start with.
// Older QuickTime files have no ftyp atom and may lead with padding atoms
// (free, skip, wide) or a preview (pnot) before moov/mdat.
var quicktimeLeadAtoms = map[string]bool{
	"ftyp": true,
	"moov": true,
	"mdat": true,
	"free": true,
	"skip": true,
	"wide": true,
	"pnot": true,
	"uuid": true,
}

// quicktimeBrand is the ftyp brand used by QuickTime files.
const quicktimeBrand = "qt  "

// quicktimeMatcher detects QuickTime files by walking the atom structure in buf
// rather than matching one fixed header layout, which h2non/filetype does and
// which misses valid files (e.g. a 24 byte ftyp atom, or a leading free atom).
//
// The first atom must be one QuickTime files start with. If it is ftyp, the
// major or a compatible brand must be "qt  " (other ftyp brands are MP4 family
// and are left to filetype's own matchers). Every atom header that fits in buf
// must have a sane size and a printable 4 character type.
func quicktimeMatcher(buf []byte) bool {
	if len(buf) < 8 {
		return false
	}
	if !quicktimeLeadAtoms[string(buf[4:8])] {
		return false
	}

	off := uint64(0)
	first := true
	for off+8 <= uint64(len(buf)) {
		size := uint64(binary.BigEndian.Uint32(buf[off : off+4]))
		atomType := buf[off+4 : off+8]
		if !isAtomType(atomType) {
			return false
		}

		header := uint64(8)
		switch size {
		case 0:
			// atom extends to the end of the file; nothing follows it
			return !first || string(atomType) != "ftyp"
		case 1:
			// 64 bit extended size follows the type
			if off+16 > uint64(len(buf)) {
				return !first || string(atomType) != "ftyp"
			}
			size = binary.BigEndian.Uint64(buf[off+8 : off+16])
			header = 16
		}
		if size < header {
			return false
		}

		if first && string(atomType) == "ftyp" && !hasQuicktimeBrand(buf[off+header:min(off+size, uint64(len(buf)))]) {
			return false
		}

		first = false
		if size > uint64(len(buf))-off {
			// the rest of this atom (usually mdat or moov) is beyond buf
			return true
		}
		off += size
	}
	return true
}

// hasQuicktimeBrand reports whether an ftyp payload (major brand, minor
// version, compatible brands) names the QuickTime brand.
func hasQuicktimeBrand(payload []byte) bool {
	if len(payload) >= 4 && string(payload[0:4]) == quicktimeBrand {
		return true
	}
	// compatible brands start after major brand (4) and minor version (4)
	for i := 8; i+4 <= len(payload); i += 4 {
		if string(payload[i:i+4]) == quicktimeBrand {
			return true
		}
	}
	return false
}

// isAtomType reports whether b looks like an atom type: 4 printable ASCII bytes.
// (Apple uses some types starting with 0xA9, e.g. ©nam, but only inside udta,
// never at the top level.)
func isAtomType(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

// ffprobeTimeout is how long ffprobe gets to read a file before checkrr gives up on it.
const ffprobeTimeout = 30 * time.Second

// probeMediaType runs ffprobe on a file that signature detection did not
// recognize. It returns "Video" if ffprobe finds a video stream (not counting
// attached cover art), "Audio" if it finds only audio, and "" if ffprobe
// cannot read the file or finds neither. timedOut is true when ffprobe ran out
// of time, which says nothing about the file itself.
func probeMediaType(ctx context.Context, path string) (mediaType string, timedOut bool) {
	probeCtx, cancel := context.WithTimeout(ctx, ffprobeTimeout)
	defer cancel()

	data, err := ffprobe.ProbeURL(probeCtx, path)
	if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
		return "", true
	}
	if err != nil || data == nil {
		return "", false
	}
	return mediaTypeFromStreams(data.Streams), false
}

func mediaTypeFromStreams(streams []*ffprobe.Stream) string {
	hasAudio := false
	for _, stream := range streams {
		if stream == nil {
			continue
		}
		switch stream.CodecType {
		case "video":
			if stream.Disposition.AttachedPic == 0 {
				return "Video"
			}
		case "audio":
			hasAudio = true
		}
	}
	if hasAudio {
		return "Audio"
	}
	return ""
}
