package features

import (
	"encoding/csv"
	"os"
	"strconv"
	"strings"

	"github.com/aetaric/checkrr/logging"
	"github.com/nicksnyder/go-i18n/v2/i18n"

	log "github.com/sirupsen/logrus"
)

type CSV struct {
	FilePath   string
	fileHandle *os.File
	fileWriter *csv.Writer
	Log        *logging.Log
	Localizer  *i18n.Localizer
}

func (c *CSV) Open() {
	var err error
	c.fileHandle, err = os.OpenFile(c.FilePath, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0660)
	if err != nil {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CSVFileCreateFailed",
			TemplateData: map[string]interface{}{
				"Error": err.Error(),
			},
		})
		c.Log.WithFields(log.Fields{"startup": true}).Fatal(message)
	}
	c.fileWriter = csv.NewWriter(c.fileHandle)
}

// Write adds a bad file. size is in bytes and runtime is in seconds; 0 means unknown and is left blank
func (c *CSV) Write(path string, t string, size int64, runtime int64, reason string) {
	// ffprobe can give us several lines. One is enough here
	reason, _, _ = strings.Cut(strings.TrimSpace(reason), "\n")
	c.fileWriter.Write([]string{path, t, blankIfZero(size), blankIfZero(runtime), strings.TrimSpace(reason)})
	c.fileWriter.Flush()
	c.Log.Debug("wrote csv entry")
}

func blankIfZero(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

func (c *CSV) Close() {
	c.fileWriter.Flush()
	c.fileHandle.Sync()
	c.fileHandle.Close()
	c.Log.Debug("closed csv file")
}
