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
	"golift.io/starr/sonarr"
)

type Sonarr struct {
	config    *starr.Config
	server    *sonarr.Sonarr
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

func (s *Sonarr) FromConfig(conf *koanf.Koanf) {
	if conf != nil {
		s.Address = conf.String("address")
		s.Process = conf.Bool("process")
		s.ApiKey = conf.String("apikey")
		s.Port = conf.Int("port")
		s.BaseURL = conf.String("baseurl")
		s.pathMaps = conf.StringMap("mappings")
		s.SSL = conf.Bool("ssl")
		s.Blocklist = conf.Bool("blocklist")
		s.Log.Debugf("Sonarr Path Maps: %v", s.pathMaps)
	} else {
		s.Process = false
	}
}

func (s *Sonarr) MatchPath(path string) bool {
	sonarrFolders, _ := s.server.GetRootFolders()
	for _, folder := range sonarrFolders {
		message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "ArrDebugCheckingPaths",
			TemplateData: map[string]interface{}{
				"Service":    "sonarr",
				"RootFolder": folder.Path,
				"File":       path,
			},
		})
		s.Log.Debug(message)
		if strings.Contains(s.translatePath(path), folder.Path) {
			return true
		}
	}
	return false
}

func (s *Sonarr) RemoveFile(path string) bool {
	var seriesID int64
	seriesList, _ := s.server.GetAllSeries()
	for _, series := range seriesList {
		if strings.Contains(s.translatePath(path), series.Path) {
			seriesID = series.ID
			files, _ := s.server.GetSeriesEpisodeFiles(seriesID)
			for _, file := range files {
				if file.Path == s.translatePath(path) {
					// grab the episodes on this file before deleting it, sonarr unlinks them after
					episodeIDs := s.episodesForFile(seriesID, file.ID)

					if s.Blocklist {
						s.blocklistFile(seriesID, episodeIDs, file.ID, file.Path)
					}

					err := s.server.DeleteEpisodeFile(file.ID)
					if err != nil {
						message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
							MessageID: "ArrErrorDeleting",
							TemplateData: map[string]interface{}{
								"Type":  "episode",
								"ID":    file.ID,
								"Error": err.Error(),
							},
						})
						s.Log.Error(message)
					}
					s.server.SendCommand(&sonarr.CommandRequest{Name: "RescanSeries", SeriesID: seriesID})
					if len(episodeIDs) > 0 {
						// only search the episodes we removed, not the whole series (#154).
						// commands sent over the api count as user invoked, so this also
						// searches unmonitored episodes
						s.server.SendCommand(&sonarr.CommandRequest{Name: "EpisodeSearch", EpisodeIDs: episodeIDs})
					} else {
						s.server.SendCommand(&sonarr.CommandRequest{Name: "SeriesSearch", SeriesID: seriesID})
					}
					return true
				}
			}
			return false
		}
	}
	return false
}

// episodesForFile returns the ids of the episodes stored in an episode file
// (more than one for multi-episode files).
func (s *Sonarr) episodesForFile(seriesID int64, fileID int64) []int64 {
	episodes, err := s.server.GetSeriesEpisodes(&sonarr.GetEpisode{SeriesID: seriesID})
	if err != nil {
		message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "ArrErrorEpisodes",
			TemplateData: map[string]interface{}{
				"ID":    seriesID,
				"Error": err.Error(),
			},
		})
		s.Log.Warn(message)
		return nil
	}
	var ids []int64
	for _, episode := range episodes {
		if episode.EpisodeFileID == fileID {
			ids = append(ids, episode.ID)
		}
	}
	return ids
}

// blocklistFile marks the release that produced a file as failed, which blocklists it
// in sonarr so the same bad release isn't grabbed again (#183).
func (s *Sonarr) blocklistFile(seriesID int64, episodeIDs []int64, fileID int64, arrPath string) {
	var records []*sonarr.HistoryRecord
	req := starr.Request{
		URI:   path.Join(sonarr.APIver, "history", "series"),
		Query: url.Values{"seriesId": []string{starr.Str(seriesID)}},
	}
	if err := s.server.GetInto(context.Background(), req, &records); err != nil {
		s.logBlocklistError(err)
		return
	}

	onFile := make(map[int64]bool, len(episodeIDs))
	for _, id := range episodeIDs {
		onFile[id] = true
	}
	var entries []historyEntry
	for _, rec := range records {
		if rec == nil || !onFile[rec.EpisodeID] {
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
		message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "ArrBlocklistNoGrab",
			TemplateData: map[string]interface{}{
				"Service": "Sonarr",
				"Path":    arrPath,
			},
		})
		s.Log.Info(message)
		return
	}

	if err := s.server.Fail(grab.ID); err != nil {
		s.logBlocklistError(err)
		return
	}
	message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "ArrBlocklisted",
		TemplateData: map[string]interface{}{
			"Service": "Sonarr",
			"Release": grab.SourceTitle,
		},
	})
	s.Log.Info(message)
}

func (s *Sonarr) logBlocklistError(err error) {
	message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "ArrBlocklistError",
		TemplateData: map[string]interface{}{
			"Service": "Sonarr",
			"Error":   err.Error(),
		},
	})
	s.Log.Warn(message)
}

func (s *Sonarr) Connect() (bool, string) {
	if s.Process {
		if s.ApiKey != "" {
			protocol := "http"
			if s.SSL {
				protocol = "https"
			}
			s.config = starr.New(s.ApiKey, fmt.Sprintf("%s://%s:%v%v", protocol, s.Address, s.Port, s.BaseURL), 0)
			s.server = sonarr.New(s.config)
			status, err := s.server.GetSystemStatus()
			if err != nil {
				return false, err.Error()
			}

			if status.Version != "" {
				message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
					MessageID: "ArrConnected",
					TemplateData: map[string]interface{}{
						"Service": "Sonarr",
					},
				})
				return true, message
			}
		} else {
			message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrMissingArgs",
				TemplateData: map[string]interface{}{
					"Service": "Sonarr",
				},
			})
			return false, message
		}
	}
	message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "ArrNoOp",
		TemplateData: map[string]interface{}{
			"Service": "Sonarr",
		},
	})
	return false, message
}

func (s Sonarr) translatePath(path string) string {
	keys := make([]string, 0, len(s.pathMaps))
	for k := range s.pathMaps {
		keys = append(keys, k)
	}
	for _, key := range keys {
		if strings.Contains(path, s.pathMaps[key]) {
			message := s.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapKey",
				TemplateData: map[string]interface{}{
					"Key": key,
				},
			})
			s.Log.Debug(message)
			message = s.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapValue",
				TemplateData: map[string]interface{}{
					"Value": s.pathMaps[key],
				},
			})
			s.Log.Debug(message)
			message = s.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapOriginal",
				TemplateData: map[string]interface{}{
					"Path": path,
				},
			})
			s.Log.Debug(message)
			replaced := strings.Replace(path, s.pathMaps[key], key, -1)
			message = s.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "ArrDebugPathMapNew",
				TemplateData: map[string]interface{}{
					"Path": replaced,
				},
			})
			s.Log.Debug(message)
			return replaced
		}
	}
	return path
}
