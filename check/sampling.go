package check

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/nicksnyder/go-i18n/v2/i18n"
)

// ffmpegWindow is the part of a file we want ffmpeg to decode. 0 seconds means all of it
type ffmpegWindow struct {
	start   float64
	seconds int64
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
		return []ffmpegWindow{{0, seconds}}
	}
	// Short file. The windows would overlap, so we might as well decode the whole thing
	if count >= (duration+seconds-1)/seconds {
		return []ffmpegWindow{{0, 0}}
	}

	windows := make([]ffmpegWindow, 0, count)
	for i := int64(0); i < count; i++ {
		start := float64(i*(duration-seconds)) / float64(count-1)
		windows = append(windows, ffmpegWindow{start, seconds})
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
		reason, err := c.ffmpegCheck(path, window)
		if err != nil {
			return quickResult{}, err
		}
		if reason != "" {
			return quickResult{reason: reason, start: window.start, suspect: window.start > 0, whole: whole}, nil
		}
	}
	return quickResult{whole: whole}, nil
}

// decodedNothing checks the output of -progress. If you seek past the end of a file that got
// cut off, ffmpeg decodes nothing and doesn't consider that an error. We do.
func (c *Checkrr) decodedNothing(progress string) string {
	for _, line := range strings.Split(progress, "\n") {
		// Yes, out_time_ms is really microseconds. out_time_us doesn't exist in older versions
		value, found := strings.CutPrefix(strings.TrimSpace(line), "out_time_ms=")
		if !found {
			continue
		}
		if n, err := strconv.ParseInt(value, 10, 64); err == nil && n > 0 {
			return ""
		}
	}
	return c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "CheckFFmpegNothingDecoded",
	})
}

func formatTimecode(seconds float64) string {
	s := int64(seconds)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}
