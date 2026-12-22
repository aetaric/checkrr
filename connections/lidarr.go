package connections

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/aetaric/checkrr/logging"
	"github.com/knadh/koanf/v2"
	"github.com/nicksnyder/go-i18n/v2/i18n"

	"golift.io/starr"
	"golift.io/starr/lidarr"
)

type Lidarr struct {
	config    *starr.Config
	server    *lidarr.Lidarr
	Process   bool
	ApiKey    string
	Address   string
	Port      int
	BaseURL   string
	SSL       bool
	Blocklist bool
	pathMaps  map[string]string
	Log       *logging.Log
	Localizer *i18n.Localizer
}

func (l *Lidarr) FromConfig(conf *koanf.Koanf) {
	if conf != nil {
		l.Address = conf.String("address")
		l.Process = conf.Bool("process")
		l.ApiKey = conf.String("apikey")
		l.Port = conf.Int("port")
		l.BaseURL = conf.String("baseurl")
		l.pathMaps = conf.StringMap("mappings")
		l.SSL = conf.Bool("ssl")
		l.Blocklist = conf.Bool("blocklist")
		l.Log.Debugf("Lidarr Path Maps: %v", l.pathMaps)
	} else {
		l.Process = false
	}
}

func (l *Lidarr) MatchPath(path string) bool {
	lidarrFolders, _ := l.server.GetRootFolders()
	for _, folder := range lidarrFolders {
		message := l.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "ArrDebugCheckingPaths",
			TemplateData: map[string]interface{}{
				"Service":    "lidarr",
				"RootFolder": folder.Path,
				"File":       path,
			},
		})
		l.Log.Debug(message)
		if strings.Contains(l.translatePath(path), folder.Path) {
			return true
		}
	}
	return false
}

func (l *Lidarr) RemoveFile(path string) bool {
	arrPath := l.translatePath(path)

	// use the longest matching artist path so "/Music/Air" doesn't win over "/Music/Air Supply"
	var artistID int64
	var artistPath string
	artists, _ := l.server.GetArtist("")
	for _, artist := range artists {
		if strings.Contains(arrPath, artist.Path) && len(artist.Path) > len(artistPath) {
			artistID = artist.ID
			artistPath = artist.Path
		}
	}
	if artistID == 0 {
		return false
	}

	// look the file up across the whole artist. the track file tells us which album it's on
	var trackFile *lidarr.TrackFile
	trackFiles, _ := l.server.GetTrackFilesForArtist(artistID)
	for _, tf := range trackFiles {
		if tf != nil && tf.Path == arrPath {
			trackFile = tf
			break
		}
	}
	if trackFile == nil {
		return false
	}

	if l.Blocklist {
		l.blocklistFile(artistID, trackFile.AlbumID, trackFile.ID, arrPath)
	}

	err := l.server.DeleteTrackFile(trackFile.ID)
	if err != nil {
		message := l.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "ArrErrorDeleting",
			TemplateData: map[string]interface{}{
				"Type":  "track",
				"ID":    trackFile.ID,
				"Error": err.Error(),
			},
		})
		l.Log.Error(message)
		return false
	}
	l.server.SendCommand(&lidarr.CommandRequest{Name: "RescanFolder", Folders: []string{artistPath}})
	l.server.SendCommand(&lidarr.CommandRequest{Name: "RefreshArtist", ArtistID: artistID})
	if trackFile.AlbumID != 0 {
		l.server.SendCommand(&lidarr.CommandRequest{Name: "AlbumSearch", AlbumIDs: []int64{trackFile.AlbumID}})
	}

	return true
}

// blocklistFile marks the release that produced a file as failed, which blocklists it
// in lidarr so the same bad release isn't grabbed again (#183). lidarr grabs whole
// albums, so this blocklists the album release.
func (l *Lidarr) blocklistFile(artistID int64, albumID int64, fileID int64, arrPath string) {
	var records []*lidarr.HistoryRecord
	query := url.Values{"artistId": []string{starr.Str(artistID)}}
	if albumID != 0 {
		query.Set("albumId", starr.Str(albumID))
	}
	req := starr.Request{URI: path.Join(lidarr.APIver, "history", "artist"), Query: query}
	if err := l.server.GetInto(context.Background(), req, &records); err != nil {
		l.logBlocklistError(err)
		return
	}

	var entries []historyEntry
	for _, rec := range records {
		if rec == nil || (albumID != 0 && rec.AlbumID != albumID) {
			continue
		}
		entries = append(entries, historyEntry{
			ID:           rec.ID,
			SourceTitle:  rec.SourceTitle,
			Date:         rec.Date,
			EventType:    rec.EventType,
			DownloadID:   rec.DownloadID,
			ImportedPath: rec.Data.ImportedPath,
		})
	}

	grab, ok := findGrabForFile(entries, []string{"trackFileImported", "downloadImported"}, fileID, arrPath)
	if !ok {
		message := l.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "ArrBlocklistNoGrab",
			TemplateData: map[string]interface{}{
				"Service": "Lidarr",
				"Path":    arrPath,
			},
		})
		l.Log.Info(message)
		return
	}

	if err := l.markFailed(grab.ID); err != nil {
		l.logBlocklistError(err)
		return
	}
	message := l.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "ArrBlocklisted",
		TemplateData: map[string]interface{}{
			"Service": "Lidarr",
			"Release": grab.SourceTitle,
		},
	})
	l.Log.Info(message)
}

// markFailed marks a history item as failed. current lidarr takes the id in the path
// like sonarr and radarr do, but starr's Fail posts it as a form body (older lidarr api),
// so try the path first and fall back to starr
func (l *Lidarr) markFailed(historyID int64) error {
	var output interface{}
	req := starr.Request{URI: path.Join(lidarr.APIver, "history", "failed", starr.Str(historyID))}
	if err := l.server.PostInto(context.Background(), req, &output); err == nil {
		return nil
	}
	return l.server.Fail(historyID)
}

func (l *Lidarr) logBlocklistError(err error) {
	message := l.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "ArrBlocklistError",
		TemplateData: map[string]interface{}{
			"Service": "Lidarr",
			"Error":   err.Error(),
		},
	})
	l.Log.Warn(message)
}

func (l *Lidarr) Connect() (bool, string) {
	if l.Process {
		if l.ApiKey != "" {
			protocol := "http"
			if l.SSL {
				protocol = "https"
			}
			l.config = starr.New(l.ApiKey, fmt.Sprintf("%s://%s:%v%v", protocol, l.Address, l.Port, l.BaseURL), 0)
			l.server = lidarr.New(l.config)
			status, err := l.server.GetSystemStatus()
			if err != nil {
				return false, err.Error()
			}

			if status.Version != "" {
				message := l.Localizer.MustLocalize(&i18n.LocalizeConfig{
					MessageID: "ArrConnected",
					TemplateData: map[string]interface{}{
						"Service": "Lidarr",
					},
				})
				return true, message
			}
		} else {
			message := l.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrMissingArgs",
				TemplateData: map[string]interface{}{
					"Service": "Lidarr",
				},
			})
			return false, message
		}
	}
	message := l.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "ArrNoOp",
		TemplateData: map[string]interface{}{
			"Service": "Lidarr",
		},
	})
	return false, message
}

func (l Lidarr) translatePath(path string) string {
	keys := make([]string, 0, len(l.pathMaps))
	for k := range l.pathMaps {
		keys = append(keys, k)
	}
	for _, key := range keys {
		if strings.Contains(path, l.pathMaps[key]) {
			message := l.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapKey",
				TemplateData: map[string]interface{}{
					"Key": key,
				},
			})
			l.Log.Debug(message)
			message = l.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapValue",
				TemplateData: map[string]interface{}{
					"Value": l.pathMaps[key],
				},
			})
			l.Log.Debug(message)
			message = l.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapOriginal",
				TemplateData: map[string]interface{}{
					"Path": path,
				},
			})
			l.Log.Debug(message)
			replaced := strings.Replace(path, l.pathMaps[key], key, -1)
			message = l.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapNew",
				TemplateData: map[string]interface{}{
					"Path": replaced,
				},
			})
			l.Log.Debug(message)
			return replaced
		}
	}
	return path
}
