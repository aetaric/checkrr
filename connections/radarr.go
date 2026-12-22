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
	"golift.io/starr/radarr"
)

type Radarr struct {
	config    *starr.Config
	server    *radarr.Radarr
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

func (r *Radarr) FromConfig(conf *koanf.Koanf) {
	if conf != nil {
		r.Address = conf.String("address")
		r.Process = conf.Bool("process")
		r.ApiKey = conf.String("apikey")
		r.Port = conf.Int("port")
		r.BaseURL = conf.String("baseurl")
		r.pathMaps = conf.StringMap("mappings")
		r.SSL = conf.Bool("ssl")
		r.Blocklist = conf.Bool("blocklist")
		r.Log.Debugf("Radarr Path Maps: %v", r.pathMaps)
	} else {
		r.Process = false
	}
}

func (r *Radarr) MatchPath(path string) bool {
	radarrFolders, _ := r.server.GetRootFolders()
	for _, folder := range radarrFolders {
		message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "ArrDebugCheckingPaths",
			TemplateData: map[string]interface{}{
				"Service":    "radarr",
				"RootFolder": folder.Path,
				"File":       path,
			},
		})
		r.Log.Debug(message)
		if strings.Contains(r.translatePath(path), folder.Path) {
			return true
		}
	}
	return false
}

func (r *Radarr) RemoveFile(path string) bool {
	var movieID int64
	data := radarr.GetMovie{TMDBID: 0}
	movieList, _ := r.server.GetMovie(&data)
	for _, movie := range movieList {
		if strings.Contains(r.translatePath(path), movie.Path) {
			if movie.MovieFile == nil {
				// movie has no file in radarr, so it can't be the one we're looking for
				continue
			}
			movieID = movie.ID
			message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugMatchedMedia",
				TemplateData: map[string]interface{}{
					"Type": "movie",
					"ID":   movieID,
					"Path": path,
				},
			})
			r.Log.Debug(message)
			message = r.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugMatchedID",
				TemplateData: map[string]interface{}{
					"Type": "movie",
					"ID":   movie.MovieFile.ID,
				},
			})
			r.Log.Debug(message)

			if movie.MovieFile.ID != 0 {
				if r.Blocklist {
					r.blocklistFile(movieID, movie.MovieFile.ID, movie.MovieFile.Path)
				}

				err := r.server.DeleteMovieFiles(movie.MovieFile.ID)
				if err != nil {
					message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
						MessageID: "ArrErrorDeleting",
						TemplateData: map[string]interface{}{
							"Type":  "movie",
							"ID":    movie.MovieFile.ID,
							"Error": err.Error(),
						},
					})
					r.Log.Error(message)
				}
				r.server.SendCommand(&radarr.CommandRequest{Name: "RefreshMovie", MovieIDs: []int64{movieID}})
				r.server.SendCommand(&radarr.CommandRequest{Name: "MoviesSearch", MovieIDs: []int64{movieID}})
				return true
			}
		}
	}
	return false
}

// blocklistFile marks the release that produced a file as failed, which blocklists it
// in radarr so the same bad release isn't grabbed again (#183).
func (r *Radarr) blocklistFile(movieID int64, fileID int64, arrPath string) {
	var records []*radarr.HistoryRecord
	req := starr.Request{
		URI:   path.Join(radarr.APIver, "history", "movie"),
		Query: url.Values{"movieId": []string{starr.Str(movieID)}},
	}
	if err := r.server.GetInto(context.Background(), req, &records); err != nil {
		r.logBlocklistError(err)
		return
	}

	var entries []historyEntry
	for _, rec := range records {
		if rec == nil {
			continue
		}
		entries = append(entries, historyEntry{
			ID:           rec.ID,
			SourceTitle:  rec.SourceTitle,
			Date:         rec.Date,
			EventType:    rec.EventType,
			DownloadID:   rec.DownloadID,
			ImportedPath: rec.Data.ImportedPath,
			FileID:       rec.Data.FileID,
		})
	}

	grab, ok := findGrabForFile(entries, []string{"downloadFolderImported"}, fileID, arrPath)
	if !ok {
		message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "ArrBlocklistNoGrab",
			TemplateData: map[string]interface{}{
				"Service": "Radarr",
				"Path":    arrPath,
			},
		})
		r.Log.Info(message)
		return
	}

	if err := r.server.Fail(grab.ID); err != nil {
		r.logBlocklistError(err)
		return
	}
	message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "ArrBlocklisted",
		TemplateData: map[string]interface{}{
			"Service": "Radarr",
			"Release": grab.SourceTitle,
		},
	})
	r.Log.Info(message)
}

func (r *Radarr) logBlocklistError(err error) {
	message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "ArrBlocklistError",
		TemplateData: map[string]interface{}{
			"Service": "Radarr",
			"Error":   err.Error(),
		},
	})
	r.Log.Warn(message)
}

func (r *Radarr) Connect() (bool, string) {
	if r.Process {
		if r.ApiKey != "" {
			protocol := "http"
			if r.SSL {
				protocol = "https"
			}
			r.config = starr.New(r.ApiKey, fmt.Sprintf("%s://%s:%v%v", protocol, r.Address, r.Port, r.BaseURL), 0)
			r.server = radarr.New(r.config)
			status, err := r.server.GetSystemStatus()
			if err != nil {
				return false, err.Error()
			}

			if status.Version != "" {
				message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
					MessageID: "ArrConnected",
					TemplateData: map[string]interface{}{
						"Service": "Radarr",
					},
				})
				return true, message
			}
		} else {
			message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrMissingArgs",
				TemplateData: map[string]interface{}{
					"Service": "Radarr",
				},
			})
			return false, message
		}
	}
	message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "ArrNoOp",
		TemplateData: map[string]interface{}{
			"Service": "Radarr",
		},
	})
	return false, message
}

func (r Radarr) translatePath(path string) string {
	keys := make([]string, 0, len(r.pathMaps))
	for k := range r.pathMaps {
		keys = append(keys, k)
	}
	for _, key := range keys {
		if strings.Contains(path, r.pathMaps[key]) {
			message := r.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapKey",
				TemplateData: map[string]interface{}{
					"Key": key,
				},
			})
			r.Log.Debug(message)
			message = r.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapValue",
				TemplateData: map[string]interface{}{
					"Value": r.pathMaps[key],
				},
			})
			r.Log.Debug(message)
			message = r.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapOriginal",
				TemplateData: map[string]interface{}{
					"Path": path,
				},
			})
			r.Log.Debug(message)
			replaced := strings.Replace(path, r.pathMaps[key], key, -1)
			message = r.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapNew",
				TemplateData: map[string]interface{}{
					"Path": replaced,
				},
			})
			r.Log.Debug(message)
			return replaced
		}
	}
	return path
}
