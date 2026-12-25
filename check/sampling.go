package check

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/nicksnyder/go-i18n/v2/i18n"
	"gopkg.in/vansante/go-ffprobe.v2"
)

// ffmpegWindow is the part of a file we want ffmpeg to decode. 0 seconds means all of it
type ffmpegWindow struct {
	start   float64
	seconds int64
	measure bool // keep track of how much ffmpeg decoded
}

type quickResult struct {
	reason  string
	start   float64
	suspect bool // we had to seek to find this, so we can't be sure the file is bad
	whole   bool // we ended up decoding the entire file
}

// quickWindows spreads the windows out evenly from the start of the file to the end
func quickWindows(duration int64, seconds int64, count int64) []ffmpegWindow {
	// Without a duration we have no idea where to seek to, so just check the start
	if count <= 1 || duration <= 0 || seconds <= 0 {
		return []ffmpegWindow{{seconds: seconds}}
	}
	// Short file. The windows would overlap, so we might as well decode the whole thing
	if count >= (duration+seconds-1)/seconds {
		return []ffmpegWindow{{}}
	}

	windows := make([]ffmpegWindow, 0, count)
	for i := int64(0); i < count; i++ {
		start := float64(i*(duration-seconds)) / float64(count-1)
		windows = append(windows, ffmpegWindow{start: start, seconds: seconds, measure: start > 0})
	}
	return windows
}

// quickCheck runs the ffmpeg quick checks and stops at the first problem it finds
func (c *Checkrr) quickCheck(path string) (quickResult, error) {
	var duration int64
	if c.ffMpegQuickWindows > 1 {
		duration = probeRuntime(path)
	}

	windows := quickWindows(duration, c.ffMpegQuickSeconds, c.ffMpegQuickWindows)
	whole := windows[0].seconds == 0
	for _, window := range windows {
		reason, _, err := c.ffmpegCheck(path, window)
		if err != nil {
			return quickResult{}, err
		}
		if reason != "" {
			return quickResult{reason: reason, start: window.start, suspect: window.start > 0, whole: whole}, nil
		}
	}
	return quickResult{whole: whole}, nil
}

// decodedSeconds reads how far ffmpeg got from the output of -progress
func decodedSeconds(progress string) float64 {
	var decoded float64
	for _, line := range strings.Split(progress, "\n") {
		// Yes, out_time_ms is really microseconds. out_time_us doesn't exist in older versions
		value, found := strings.CutPrefix(strings.TrimSpace(line), "out_time_ms=")
		if !found {
			continue
		}
		if n, err := strconv.ParseInt(value, 10, 64); err == nil {
			decoded = math.Max(decoded, float64(n)/1e6)
		}
	}
	return decoded
}

// decodedShort compares how much of the file we decoded to how long it says it is. ffmpeg
// doesn't always consider a cut off file to be an error, but the time won't add up.
func (c *Checkrr) decodedShort(path string, decoded float64) string {
	stated := statedRuntime(path)
	if decoded >= stated*0.95 {
		return ""
	}
	return c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "CheckFFmpegDecodedShort",
		TemplateData: map[string]interface{}{
			"Decoded": formatTimecode(decoded),
			"Stated":  formatTimecode(stated),
		},
	})
}

// statedRuntime is how long the audio and video claim to be, or 0 if we can't tell. The
// runtime of the file itself includes subtitles, and those can run longer than the video.
func statedRuntime(path string) float64 {
	ctx, cancel := context.WithTimeout(context.Background(), ffprobeTimeout)
	defer cancel()
	data, err := ffprobe.ProbeURL(ctx, path)
	if err != nil || data.Format == nil {
		return 0
	}

	var longest float64
	for _, stream := range data.Streams {
		// Cover art counts as a video stream
		if stream.Disposition.AttachedPic == 1 {
			continue
		}
		if stream.CodecType == "video" || stream.CodecType == "audio" {
			longest = math.Max(longest, streamRuntime(stream))
		}
	}
	if longest == 0 {
		return data.Format.DurationSeconds
	}
	if data.Format.DurationSeconds > 0 {
		return math.Min(longest, data.Format.DurationSeconds)
	}
	return longest
}

func streamRuntime(stream *ffprobe.Stream) float64 {
	if seconds, err := strconv.ParseFloat(stream.Duration, 64); err == nil {
		return seconds
	}
	// mkv keeps it in a tag instead, and some versions of mkvmerge add the language to the name
	for name, value := range stream.TagList {
		if !strings.HasPrefix(strings.ToUpper(name), "DURATION") {
			continue
		}
		var hours, minutes, seconds float64
		if n, _ := fmt.Sscanf(fmt.Sprint(value), "%f:%f:%f", &hours, &minutes, &seconds); n == 3 {
			return hours*3600 + minutes*60 + seconds
		}
	}
	return 0
}

func formatTimecode(seconds float64) string {
	s := int64(seconds)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}
