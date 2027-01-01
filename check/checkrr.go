package check

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aetaric/checkrr/logging"
	"github.com/knadh/koanf/v2"
	"github.com/nicksnyder/go-i18n/v2/i18n"

	"github.com/aetaric/checkrr/connections"
	"github.com/aetaric/checkrr/features"
	"github.com/aetaric/checkrr/hidden"
	"github.com/aetaric/checkrr/notifications"
	"github.com/h2non/filetype"
	"github.com/h2non/filetype/matchers"
	"github.com/kalafut/imohash"
	log "github.com/sirupsen/logrus"
	bolt "go.etcd.io/bbolt"
	"gopkg.in/vansante/go-ffprobe.v2"
)

var (
	// acceptedFFmpegHwaccel is used to sanitize configuration
	// Values from: https://trac.ffmpeg.org/wiki/HWAccelIntro#PlatformAPIAvailability
	// Note: We do not accept auto here, as we need to set a proper
	// hwaccel_output_format and there is no auto.
	acceptedFFmpegHwaccel = []string{
		"none", "amf", "opencl", "vaapi", "vdpau", "vulkan", "cuda", "qsv",
	}
)

type Checkrr struct {
	Stats                     features.Stats
	DB                        *bolt.DB
	Running                   bool
	csv                       features.CSV
	notifications             notifications.Notifications
	sonarr                    []connections.Sonarr
	radarr                    []connections.Radarr
	lidarr                    []connections.Lidarr
	ignoreExts                []string
	ignorePaths               []string
	removeVideo               []string
	removeAudio               []string
	removeLang                []string
	removeSubtitle            []string
	ignoreHidden              bool
	requireAudio              bool
	ffProbe                   bool
	ffMpegFull                bool
	ffMpegQuick               bool
	ffMpegQuickSeconds        int64
	ffMpegQuickWindows        int64
	ffMpegQuickConfirm        bool
	ffMpegHwaccel             string
	ffMpegHwaccelDevice       string
	ffMpegHwaccelOutputFormat string
	FullConfig                *koanf.Koanf
	config                    *koanf.Koanf
	Chan                      *chan []string
	Logger                    *logging.Log
	Localizer                 *i18n.Localizer
}

func (c *Checkrr) Run() {

	// Prevent multiple checkrr goroutines from running
	if !c.Running {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckDebugMultiRun",
		})
		c.Logger.Debug(message)
		c.Running = true
	} else {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckMultiRunError",
		})
		c.Logger.Error(message)
		return
	}

	c.Stats = features.Stats{Log: *c.Logger, DB: c.DB, Localizer: c.Localizer}
	c.Stats.FromConfig(*c.FullConfig.Cut("stats"))

	// Connect to Sonarr, Radarr, and Lidarr
	c.connectServices()

	// Connect to notifications
	c.connectNotifications()

	// Setup CSV writer
	if c.config.String("csvfile") != "" {
		c.csv = features.CSV{FilePath: c.config.String("csvfile"), Log: c.Logger, Localizer: c.Localizer}
		c.csv.Open()
	}

	c.ignoreExts = c.config.Strings("ignoreexts")
	c.ignorePaths = c.config.Strings("ignorepaths")
	c.removeVideo = c.config.Strings("removevideo")
	c.removeAudio = c.config.Strings("removeaudio")
	c.removeLang = c.config.Strings("removelang")
	c.removeSubtitle = c.config.Strings("removesubtitle")
	c.ignoreHidden = c.config.Bool("ignorehidden")
	c.requireAudio = c.config.Bool("requireaudio")
	c.ffMpegFull = c.config.Bool("ffmpeg-full")
	c.ffMpegQuick = c.config.Bool("ffmpeg-quick")
	c.ffMpegQuickSeconds = c.config.Int64("ffmpeg-quick-seconds")
	c.ffMpegQuickWindows = c.config.Int64("ffmpeg-quick-windows")
	c.ffMpegQuickConfirm = c.config.Bool("ffmpeg-quick-confirm")
	c.ffMpegHwaccel = c.config.String("ffmpeg-hwaccel")
	c.ffMpegHwaccelDevice = c.config.String("ffmpeg-hwaccel-device")
	c.ffMpegHwaccelOutputFormat = c.config.String("ffmpeg-hwaccel-output-format")
	c.ffProbe = c.config.Bool("ffprobe")

	// warn if ffprobe is disabled and defined flags need it
	if !c.ffProbe {
		if len(c.removeVideo) > 0 {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckFFProbeDisabled",
				TemplateData: map[string]interface{}{
					"Option": "removevideo",
				},
			})
			c.Logger.Warn(message)
		}
		if len(c.removeAudio) > 0 {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckFFProbeDisabled",
				TemplateData: map[string]interface{}{
					"Option": "removeaudio",
				},
			})
			c.Logger.Warn(message)
		}
		if len(c.removeLang) > 0 {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckFFProbeDisabled",
				TemplateData: map[string]interface{}{
					"Option": "removelang",
				},
			})
			c.Logger.Warn(message)
		}
		if len(c.removeSubtitle) > 0 {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckFFProbeDisabled",
				TemplateData: map[string]interface{}{
					"Option": "removesubtitle",
				},
			})
			c.Logger.Warn(message)
		}
		if c.requireAudio {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckFFProbeDisabled",
				TemplateData: map[string]interface{}{
					"Option": "requireaudio",
				},
			})
			c.Logger.Warn(message)
		}
	}

	// set hwaccel to "none" if unset
	if c.ffMpegHwaccel == "" {
		c.ffMpegHwaccel = "none"
	}

	// exit with a hard error if hwaccel is unknown or not accepted
	if !slices.Contains(acceptedFFmpegHwaccel, c.ffMpegHwaccel) {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckHwaccelInvalid",
			TemplateData: map[string]interface{}{
				"Value":     c.ffMpegHwaccel,
				"Supported": strings.Join(acceptedFFmpegHwaccel, ", "),
			},
		})
		c.Logger.Fatal(message)
	}

	// warn user if hwaccel is disabled but other hwaccel options are set
	if c.ffMpegHwaccel == "none" {
		if c.ffMpegHwaccelDevice != "" {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckHwaccelOptionUnused",
				TemplateData: map[string]interface{}{
					"Option": "ffmpeg-hwaccel-device",
				},
			})
			c.Logger.Warn(message)
		}
		if c.ffMpegHwaccelOutputFormat != "" {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckHwaccelOptionUnused",
				TemplateData: map[string]interface{}{
					"Option": "ffmpeg-hwaccel-output-format",
				},
			})
			c.Logger.Warn(message)
		}
	} else {
		// set hwaccelOutputFormat to a sane default value if hwaccel is enabled
		if c.ffMpegHwaccelOutputFormat == "" {
			c.ffMpegHwaccelOutputFormat = c.ffMpegHwaccel
		}

		// validate that ffmpeg hwaccel device exists and we have permissions to open it
		// moved to it's own function to avoid having many nested if statements
		if c.ffMpegHwaccelDevice != "" {
			c.validateFFmpegDevice()
		}
	}

	registerMatchers()

	c.Stats.Start()

	c.Logger.Debug(c.config.Strings("checkpath"))

	for _, path := range c.config.Strings("checkpath") {
		c.Logger.WithFields(log.Fields{"startup": true}).Debugf("Path: %v", path)

		// load known bad files when auto pruning is enabled
		var badFiles map[string]bool
		if c.config.Bool("autoprune") {
			var err error
			badFiles, err = c.badFilesUnder(path)
			if err != nil {
				c.Logger.Warn(err)
			}
		}

		err := filepath.WalkDir(path, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				// a folder checkrr can't read. report it and skip it, returning the error
				// would stop the walk and leave the rest of the library unchecked
				if errors.Is(err, fs.ErrPermission) && d != nil {
					badFiles = nil // skip pruning this partially-scanned root
					c.reportPermissionProblem(path, err)
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
					MessageID: "CheckWalkDirError",
					TemplateData: map[string]interface{}{
						"Path": path,
					},
				})
				c.Logger.Warn(message)
				return err // we need to return here. we will fail all checks otherwise.
			}
			if !d.IsDir() {
				var ignore = false

				ext := filepath.Ext(path)
				for _, v := range c.ignoreExts {
					if strings.EqualFold(v, ext) {
						ignore = true
					}
				}

				if c.ignoreHidden {
					i, _ := hidden.IsHidden(path)
					if !ignore {
						ignore = i
					}
				}

				for _, v := range c.ignorePaths {
					if strings.Contains(path, v) {
						if !ignore {
							ignore = true
						}
					}
				}

				if !ignore {
					c.Stats.FilesChecked++
					c.Stats.Write("FilesChecked", c.Stats.FilesChecked)
					var hash []byte

					err := c.DB.View(func(tx *bolt.Tx) error {
						b := tx.Bucket([]byte("Checkrr"))
						hash = bytes.Clone(b.Get([]byte(path)))
						return nil
					})
					if err != nil {
						message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
							MessageID: "DBAccessFail",
							TemplateData: map[string]interface{}{
								"Error": err.Error(),
							},
						})
						c.Logger.Fatal(message)
					}

					var healthy bool
					if hash == nil {
						message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
							MessageID: "CheckDebugHashNotFound",
							TemplateData: map[string]interface{}{
								"Path": path,
							},
						})
						c.Logger.WithFields(log.Fields{"DB Hash": "Not Found"}).Debug(message)
						healthy = c.checkFile(path)
					} else {
						message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
							MessageID: "CheckDebugDBHash",
							TemplateData: map[string]interface{}{
								"Hash": hash,
							},
						})
						c.Logger.WithFields(log.Fields{"DB Hash": "Found"}).Debug(message)

						filehash := imohash.New()
						sum, hashErr := filehash.SumFile(path)

						message = c.Localizer.MustLocalize(&i18n.LocalizeConfig{
							MessageID: "CheckDebugFileHash",
							TemplateData: map[string]interface{}{
								"Hash": hex.EncodeToString(sum[:]),
							},
						})
						c.Logger.WithFields(log.Fields{"DB Hash": "Found", "File Hash": "Computed"}).Debug(message)

						if hashErr != nil || !bytes.Equal(sum[:], hash) {
							c.Logger.WithFields(log.Fields{"Hash Match": false}).Infof("\"%v\"", path)
							c.Stats.HashMismatches++
							c.Stats.Write("HashMismatches", c.Stats.HashMismatches)
							healthy = c.checkFile(path)
						} else {
							c.Logger.WithFields(log.Fields{"Hash Match": true}).Infof("\"%v\"", path)
							healthy = true
							c.Stats.HashMatches++
							c.Stats.Write("HashMatches", c.Stats.HashMatches)
						}
					}
					if !healthy {
						// preserve this failure even if file is removed during the scan
						delete(badFiles, path)
					} else if _, flagged := badFiles[path]; flagged {
						badFiles[path] = true
					}
				} else {
					c.Logger.WithFields(log.Fields{"Ignored": true}).Debugf("\"%s\"", path)
				}
			}
			return nil
		})
		if err != nil {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckGenericError",
				TemplateData: map[string]interface{}{
					"Error": err.Error(),
				},
			})
			c.Logger.WithFields(log.Fields{"path": path}).Error(message)
		} else if len(badFiles) > 0 {
			if err := c.pruneBadFiles(badFiles); err != nil {
				c.Logger.WithFields(log.Fields{"path": path}).Warn(err)
			}
		}
	}

	title := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsRunFinishTitle",
	})
	desc := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsRunFinishDesc",
	})
	c.notifications.Notify(title, desc, "endrun", "")
	c.Stats.Stop()
	c.Stats.Render()

	// Splunk sends in the background, let it finish before we exit
	c.notifications.Wait()
	c.Stats.Wait()

	if c.config.String("csvfile") != "" {
		c.csv.Close()
	}
	c.Running = false
	ch := *c.Chan
	ch <- []string{"time"}
}

func (c *Checkrr) FromConfig(conf *koanf.Koanf) {
	c.config = conf
}

func (c *Checkrr) connectServices() {
	if c.FullConfig.Get("arr") != nil {
		arrConfig := c.FullConfig.Cut("arr")
		arrKeys := c.FullConfig.Cut("arr").Keys()
		for _, key := range arrKeys {
			if strings.Contains(key, "service") {
				k := strings.Split(key, ".")[0]
				config := arrConfig.Cut(k)

				if config.String("service") == "sonarr" {
					sonarr := connections.Sonarr{Log: c.Logger, Localizer: c.Localizer}
					sonarr.FromConfig(config)
					sonarrConnected, sonarrMessage := sonarr.Connect()
					message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
						MessageID: "ArrConnectField",
						TemplateData: map[string]interface{}{
							"Arr":     k,
							"Service": "Sonarr",
						},
					})
					c.Logger.WithFields(log.Fields{"Startup": true, message: sonarrConnected}).Info(sonarrMessage)
					if sonarrConnected {
						c.sonarr = append(c.sonarr, sonarr)
					}
				}

				if config.String("service") == "radarr" {
					radarr := connections.Radarr{Log: c.Logger, Localizer: c.Localizer}
					radarr.FromConfig(config)
					radarrConnected, radarrMessage := radarr.Connect()
					message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
						MessageID: "ArrConnectField",
						TemplateData: map[string]interface{}{
							"Arr":     k,
							"Service": "Radarr",
						},
					})
					c.Logger.WithFields(log.Fields{"Startup": true, message: radarrConnected}).Info(radarrMessage)
					if radarrConnected {
						c.radarr = append(c.radarr, radarr)
					}
				}

				if config.String("service") == "lidarr" {
					lidarr := connections.Lidarr{Log: c.Logger, Localizer: c.Localizer}
					lidarr.FromConfig(config)
					lidarrConnected, lidarrMessage := lidarr.Connect()
					message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
						MessageID: "ArrConnectField",
						TemplateData: map[string]interface{}{
							"Arr":     k,
							"Service": "Lidarr",
						},
					})
					c.Logger.WithFields(log.Fields{"Startup": true, message: lidarrConnected}).Info(lidarrMessage)
					if lidarrConnected {
						c.lidarr = append(c.lidarr, lidarr)
					}
				}
			}
		}
	}
}

func (c *Checkrr) connectNotifications() {
	if c.FullConfig.Cut("notifications") != nil {
		c.notifications = notifications.Notifications{Log: c.Logger, Localizer: c.Localizer}
		c.notifications.FromConfig(c.FullConfig.Cut("notifications"))
		c.notifications.Connect()
	} else {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "NotificationsNone",
		})
		c.Logger.WithFields(log.Fields{"Startup": true, "Notifications Connected": false}).Warn(message)
	}
	title := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsRunStartedTitle",
	})
	desc := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsRunStartedDesc",
	})
	c.notifications.Notify(title, desc, "startrun", "")
}

func (c *Checkrr) checkFile(path string) (healthy bool) {
	ctx := context.Background()

	// This seems like an insane number, but it's only 33KB and will allow detection of all file types via the filetype library
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			c.reportPermissionProblem(path, err)
			return
		}
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckErrorReading",
			TemplateData: map[string]interface{}{
				"Path":  path,
				"Error": err.Error(),
			},
		})
		c.Logger.WithFields(log.Fields{"fileopen": true}).Warn(message)
		return
	}

	buf := make([]byte, 33000)
	n, err := io.ReadFull(f, buf)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		// file is smaller than buf; that's fine
		err = nil
	}
	// only look at bytes actually read, not zero padding past the end of small files
	buf = buf[:n]
	closeErr := f.Close()
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			c.reportPermissionProblem(path, err)
			return
		}
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckErrorReading",
			TemplateData: map[string]interface{}{
				"Path":  path,
				"Error": err.Error(),
			},
		})
		c.Logger.WithFields(log.Fields{"fileopen": true}).Warn(message)
		return
	}
	if closeErr != nil {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckErrorClosing",
			TemplateData: map[string]interface{}{
				"Path":  path,
				"Error": closeErr.Error(),
			},
		})
		c.Logger.WithFields(log.Fields{"fileopen": true}).Warn(message)
		return
	}
	var detectedFileType string
	var formatLong string

	mediaType := ""
	if filetype.IsAudio(buf) {
		mediaType = "Audio"
	} else if filetype.IsVideo(buf) {
		mediaType = "Video"
	}
	isOther := mediaType == "" && (filetype.IsImage(buf) || filetype.IsDocument(buf) || http.DetectContentType(buf) == "text/plain; charset=utf-8")

	// Signature detection can miss valid media (see #107). Before treating a file as
	// unknown (which deletes it), ask ffprobe whether it actually holds audio or video.
	if mediaType == "" && !isOther && c.ffProbe {
		var timedOut bool
		mediaType, timedOut = probeMediaType(ctx, path)
		if timedOut {
			c.ffprobeTimedOut(path)
			return
		}
		if mediaType != "" {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckFFProbeFallback",
				TemplateData: map[string]interface{}{
					"Path": path,
					"Type": mediaType,
				},
			})
			c.Logger.WithFields(log.Fields{"FFProbe": true, "Type": mediaType}).Info(message)
		}
	}

	// isOther is never stale here. ffprobe only runs when isOther is false, so if ffprobe
	// found media isOther is still false (and mediaType gets checked first anyway)
	if mediaType != "" {
		if mediaType == "Audio" {
			c.Stats.AudioFiles++
			c.Stats.Write("AudioFiles", c.Stats.AudioFiles)
			detectedFileType = "Audio"
		} else {
			c.Stats.VideoFiles++
			c.Stats.Write("VideoFiles", c.Stats.VideoFiles)
			detectedFileType = "Video"
		}
		// FFProbe checks
		if c.ffProbe {
			probeCtx, probeCancel := context.WithTimeout(ctx, ffprobeTimeout)
			// go-ffprobe runs with -loglevel fatal, which hides why a file failed.
			// error level gets us ffprobe's actual reason
			data, err := ffprobe.ProbeURL(probeCtx, path, "-loglevel", "error")
			timedOut := errors.Is(probeCtx.Err(), context.DeadlineExceeded)
			probeCancel()
			if timedOut {
				// slow storage, not a bad file. skip it and it gets checked again next run
				c.ffprobeTimedOut(path)
				return
			}
			if err != nil {
				message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
					MessageID: "CheckErrorReading",
					TemplateData: map[string]interface{}{
						"Path":  path,
						"Error": err.Error(),
					},
				})
				c.Logger.WithFields(log.Fields{"FFProbe": "failed", "Type": detectedFileType}).Warn(message)
				reason := ffprobeReason(err, path)
				if strings.Contains(reason, "Permission denied") {
					// a new copy from an arr would have the same problem, so don't send it
					c.reportPermissionProblem(path, err)
				} else {
					// use ffprobe's reason instead of "data problem" so people can see what went wrong
					c.deleteFile(path, reason)
				}
				data, buf, err = nil, nil, nil
				return
			}
			c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": detectedFileType, "FFProbe": true}).Info(data.Format.Filename)

			c.Logger.Debug(data.Format.FormatName)

			if c.requireAudio {
				hasAudio := false
				for _, stream := range data.Streams {
					if stream.CodecType == "audio" {
						hasAudio = true
						break
					}
				}

				if !hasAudio {
					message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
						MessageID: "CheckNoAudioStream",
						TemplateData: map[string]interface{}{
							"Path": path,
						},
					})
					c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": detectedFileType, "FFProbe": true, "NoAudio": true}).Info(message)
					c.deleteFile(path, "no audio streams")
					return
				}
			}

			if detectedFileType == "Video" {
				for _, stream := range data.Streams {
					c.Logger.Debug(stream.CodecName)
					for _, codec := range c.removeVideo {
						if stream.CodecName == codec {
							message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
								MessageID: "CheckFormatDetected",
								TemplateData: map[string]interface{}{
									"Codec": stream.CodecName,
								},
							})
							c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": detectedFileType, "FFProbe": true, "Codec": stream.CodecName}).Info(message)
							c.deleteFile(path, "video codec")
							return
						}
					}
					for _, codec := range c.removeAudio {
						if stream.CodecName == codec {
							message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
								MessageID: "CheckFormatDetected",
								TemplateData: map[string]interface{}{
									"Codec": stream.CodecName,
								},
							})
							c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": detectedFileType, "FFProbe": true, "Codec": stream.CodecName}).Info(message)
							c.deleteFile(path, "audio codec")
							return
						}
					}
					for _, language := range c.removeLang {
						streamlang, err := stream.TagList.GetString("Language")
						if err == nil {
							if streamlang == language {
								message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
									MessageID: "CheckFormatDetected",
									TemplateData: map[string]interface{}{
										"Codec": streamlang,
									},
								})
								c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": detectedFileType, "FFProbe": true, "Codec": stream.CodecName, "Language": streamlang}).Info(message)
								c.deleteFile(path, "audio lang")
								return
							}
						} else {
							message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
								MessageID: "CheckAudioStreamError",
							})
							c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": detectedFileType, "FFProbe": true, "Codec": stream.CodecName, "Language": "unknown"}).Warn(message)
							//c.deleteFile(path, audio lang)
						}
					}
					for _, codec := range c.removeSubtitle {
						// ffprobe's names are lowercase, but people will write WebVTT
						if stream.CodecType == "subtitle" && strings.EqualFold(stream.CodecName, codec) {
							message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
								MessageID: "CheckFormatDetected",
								TemplateData: map[string]interface{}{
									"Codec": stream.CodecName,
								},
							})
							c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": detectedFileType, "FFProbe": true, "Codec": stream.CodecName}).Info(message)
							c.deleteFile(path, "subtitle codec")
							return
						}
					}
				}
			} else {
				if data.FirstAudioStream() != nil {
					c.Logger.Debug(data.FirstAudioStream().CodecName)
					for _, stream := range data.Streams {
						c.Logger.Debug(stream.CodecName)
						for _, codec := range c.removeAudio {
							if stream.CodecName == codec {
								message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
									MessageID: "CheckFormatDetected",
									TemplateData: map[string]interface{}{
										"Codec": stream.CodecName,
									},
								})
								c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": detectedFileType, "FFProbe": true, "Codec": stream.CodecName}).Info(message)
								c.deleteFile(path, "audio codec")
								return
							}
						}
					}
				} else {
					message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
						MessageID: "CheckAudioStreamMissing",
						TemplateData: map[string]interface{}{
							"Path": path,
						},
					})
					c.Logger.WithFields(log.Fields{"Format": data.Format.FormatLongName, "Type": detectedFileType, "FFProbe": true, "Codec": "unknown"}).Info(message)
					c.deleteFile(path, "no audio in video")
					return
				}
			}
			formatLong = data.Format.FormatLongName
			buf, data = nil, nil
		}

		fullCheck := c.ffMpegFull
		suspect := false

		// FFMPEG quick checks
		if c.ffMpegQuick {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckDebugFFmpegQuick",
				TemplateData: map[string]interface{}{
					"Seconds": c.ffMpegQuickSeconds,
				},
			})
			c.Logger.WithFields(log.Fields{"FFMPEG-quick": true}).Debug(message)
			quick, err := c.quickCheck(path)
			if err != nil {
				// ffmpeg itself failed (missing, killed, no gpu, etc), which says nothing about the
				// file. no hash is stored, so it gets checked again next run
				c.Logger.WithFields(log.Fields{"FFMPEG-quick": true}).Error(err)
				return
			}
			if quick.reason != "" && !quick.suspect {
				c.deleteFile(path, quick.reason)
				return
			}
			if quick.suspect {
				if !fullCheck && !c.ffMpegQuickConfirm {
					c.reportSuspect(path, quick.reason, quick.start)
					return
				}
				message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
					MessageID: "CheckFFmpegConfirm",
					TemplateData: map[string]interface{}{
						"Time":  formatTimecode(quick.start),
						"Path":  path,
						"Error": quick.reason,
					},
				})
				c.Logger.WithFields(log.Fields{"FFMPEG-quick": true}).Info(message)
				fullCheck = true
				suspect = true
			} else if quick.whole {
				// We already decoded the whole file. No sense in doing it twice
				fullCheck = false
			}
		}

		// FFMPEG full checks
		if fullCheck {
			c.Logger.WithFields(log.Fields{"FFMPEG-Full": true}).Debug("Running FFmpeg, Full")
			out, decoded, err := c.ffmpegCheck(path, ffmpegWindow{measure: suspect})
			if err != nil {
				// ffmpeg itself failed (missing, killed, no gpu, etc), which says nothing about the
				// file. no hash is stored, so it gets checked again next run
				c.Logger.WithFields(log.Fields{"FFMPEG-Full": true}).Error(err)
				return
			}
			if out != "" {
				c.deleteFile(path, out)
				return
			}
			if suspect {
				// ffmpeg is happy, but make sure there isn't a chunk of the file missing
				if short := c.decodedShort(path, decoded); short != "" {
					c.reportSuspect(path, short, decoded)
					return
				}
			}
		}

		// File hashing
		fileHash := imohash.New()
		sum, hashErr := fileHash.SumFile(path)
		if hashErr != nil {
			c.Logger.WithFields(log.Fields{"path": path}).Warn(hashErr)
			return
		}

		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckNewFileHash",
			TemplateData: map[string]interface{}{
				"Hash": sum,
			},
		})
		c.Logger.WithFields(log.Fields{"Format": formatLong, "Type": detectedFileType, "File Hashed": true}).Debug(message)

		err := c.DB.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket([]byte("Checkrr"))
			err := b.Put([]byte(path), sum[:])
			return err
		})
		if err != nil {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "DBFailure",
				TemplateData: map[string]interface{}{
					"Error": err.Error(),
				},
			})
			c.Logger.WithFields(log.Fields{"Format": formatLong, "Type": detectedFileType, "DB Update": "Failure"}).Warn(message)
		}

		return err == nil
	} else if isOther {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckInvalidFile",
			TemplateData: map[string]interface{}{
				"Path": path,
			},
		})
		c.Logger.WithFields(log.Fields{"FFProbe": false, "Type": "Other"}).Info(message)
		buf = nil
		c.Stats.NonVideo++
		c.Stats.Write("NonVideo", c.Stats.NonVideo)
		return
	}

	content := http.DetectContentType(buf)
	message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "CheckDebugFileType",
		TemplateData: map[string]interface{}{
			"Path":    path,
			"Content": content,
		},
	})
	c.Logger.WithFields(log.Fields{"FFProbe": false, "Type": "Unknown"}).Debug(message)
	buf = nil

	message = c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "CheckNotRecognized",
		TemplateData: map[string]interface{}{
			"Path": path,
		},
	})
	c.Logger.WithFields(log.Fields{"FFProbe": false, "Type": "Unknown"}).Info(message)

	title := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsUnknownFileTitle",
	})
	desc := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsUnknownFileDesc",
		TemplateData: map[string]interface{}{
			"Path": path,
		},
	})
	c.notifications.Notify(title, desc, "unknowndetected", path)

	c.Stats.UnknownFileCount++
	c.Stats.Write("UnknownFiles", c.Stats.UnknownFileCount)
	c.deleteFile(path, "not recognized")
	return
}

func (c *Checkrr) deleteFile(path string, reason string) {
	// get these now, the file is gone once an arr has handled it
	size := fileSize(path)
	runtime := probeRuntime(path)

	title := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsReacquireTitle",
	})
	for _, sonarr := range c.sonarr {
		if sonarr.Process && sonarr.MatchPath(path) {
			sonarr.RemoveFile(path)
			desc := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "NotificationsReacquireDesc",
				TemplateData: map[string]interface{}{
					"Path":    path,
					"Service": "sonarr",
				},
			})
			c.notifications.Notify(title, desc, "reacquire", path)
			c.Stats.SonarrSubmissions++
			c.Stats.Write("Sonarr", c.Stats.SonarrSubmissions)
			c.recordBadFile(path, "sonarr", reason, size, runtime)
			c.notifyProblem(path, reason, "sonarr")
			return
		}
	}
	for _, radarr := range c.radarr {
		if radarr.Process && radarr.MatchPath(path) {
			radarr.RemoveFile(path)
			desc := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "NotificationsReacquireDesc",
				TemplateData: map[string]interface{}{
					"Path":    path,
					"Service": "radarr",
				},
			})
			c.notifications.Notify(title, desc, "reacquire", path)
			c.Stats.RadarrSubmissions++
			c.Stats.Write("Radarr", c.Stats.RadarrSubmissions)
			c.recordBadFile(path, "radarr", reason, size, runtime)
			c.notifyProblem(path, reason, "radarr")
			return
		}
	}
	for _, lidarr := range c.lidarr {
		if lidarr.Process && lidarr.MatchPath(path) {
			lidarr.RemoveFile(path)
			desc := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "NotificationsReacquireDesc",
				TemplateData: map[string]interface{}{
					"Path":    path,
					"Service": "lidarr",
				},
			})
			c.notifications.Notify(title, desc, "reacquire", path)
			c.Stats.LidarrSubmissions++
			c.Stats.Write("Lidarr", c.Stats.LidarrSubmissions)
			c.recordBadFile(path, "lidarr", reason, size, runtime)
			c.notifyProblem(path, reason, "lidarr")
			return
		}
	}
	message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "CheckUnknownFile",
		TemplateData: map[string]interface{}{
			"Path": path,
		},
	})
	c.Logger.WithFields(log.Fields{"Unknown File": true}).Info(message)
	c.recordBadFile(path, "unknown", reason, size, runtime)
	c.notifyProblem(path, reason, "")
}

// notifyProblem sends a problemdetected notification for a bad file, with the reason and
// what checkrr did about it (#133). reacquire only fires when an arr picked the file up,
// so without this a bad file outside the arrs never got a notification
func (c *Checkrr) notifyProblem(path string, reason string, service string) {
	messageID := "NotificationsProblemDescNotHandled"
	if service != "" {
		messageID = "NotificationsProblemDesc"
	}
	title := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsProblemTitle",
	})
	desc := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: messageID,
		TemplateData: map[string]interface{}{
			"Path":    path,
			"Reason":  shortReason(reason),
			"Service": service,
		},
	})
	c.notifications.Notify(title, desc, "problemdetected", path)
}

// reportSuspect records a file that might be bad. Seeking can make ffmpeg complain about
// perfectly good files, so we never want to send these to an arr.
func (c *Checkrr) reportSuspect(path string, problem string, start float64) {
	timecode := formatTimecode(start)
	message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "CheckSuspectFile",
		TemplateData: map[string]interface{}{
			"Time":  timecode,
			"Path":  path,
			"Error": problem,
		},
	})
	c.Logger.WithFields(log.Fields{"FFMPEG-quick": true}).Warn(message)

	reason := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "CheckSuspectReason",
		TemplateData: map[string]interface{}{
			"Time":  timecode,
			"Error": problem,
		},
	})
	c.recordBadFile(path, "unknown", reason, fileSize(path), probeRuntime(path))

	title := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsProblemTitle",
	})
	desc := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsSuspectDesc",
		TemplateData: map[string]interface{}{
			"Time":  timecode,
			"Path":  path,
			"Error": shortReason(problem),
		},
	})
	c.notifications.Notify(title, desc, "problemdetected", path)
}

// ffprobeTimedOut logs a file ffprobe couldn't read in time. it isn't recorded as a bad
// file or sent to an arr, and no hash is stored, so the next run checks it again
func (c *Checkrr) ffprobeTimedOut(path string) {
	message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "CheckFFProbeTimeout",
		TemplateData: map[string]interface{}{
			"Path":    path,
			"Seconds": int(ffprobeTimeout.Seconds()),
		},
	})
	c.Logger.WithFields(log.Fields{"FFProbe": "timeout"}).Warn(message)
}

// reportPermissionProblem surfaces a file or folder checkrr isn't allowed to read. it's
// recorded and notified as a problem but not sent to an arr: the file is probably fine,
// and a new copy would end up with the same owner and permissions anyway
func (c *Checkrr) reportPermissionProblem(path string, err error) {
	message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "CheckPermissionDenied",
		TemplateData: map[string]interface{}{
			"Path":  path,
			"Error": err.Error(),
		},
	})
	c.Logger.WithFields(log.Fields{"Permissions": false}).Warn(message)
	c.recordBadFile(path, "unknown", "permission denied", fileSize(path), 0)

	title := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsProblemTitle",
	})
	desc := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
		MessageID: "NotificationsProblemDescPermission",
		TemplateData: map[string]interface{}{
			"Path": path,
		},
	})
	c.notifications.Notify(title, desc, "problemdetected", path)
}

// ffprobeReason pulls ffprobe's own message out of a go-ffprobe error, which looks like
// "error running ffprobe [<details>\n<path>: Invalid data found when processing input\n] exit status 1".
// ffprobe puts its summary last, so move that to the front (notifications only show the
// first line) and keep the details after it. the file path is dropped since we already have it
func ffprobeReason(err error, path string) string {
	msg := err.Error()
	start := strings.Index(msg, "[")
	end := strings.LastIndex(msg, "]")
	if start < 0 || end <= start {
		return "ffprobe: " + strings.TrimSpace(msg)
	}

	var lines []string
	for _, line := range strings.Split(msg[start+1:end], "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), path+": "))
		if line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return "ffprobe: " + strings.TrimSpace(msg)
	}

	summary := lines[len(lines)-1]
	details := lines[:len(lines)-1]
	if len(details) == 0 {
		return "ffprobe: " + summary
	}
	return "ffprobe: " + summary + "\n" + strings.Join(details, "\n")
}

// shortReason trims a bad file reason down for notifications. ffmpeg reasons are its
// whole stderr output, which can be thousands of lines and blow past message limits
// (pushover is 1024 chars), so keep the first line and cap it
func shortReason(reason string) string {
	const maxLen = 200
	lines := strings.Split(strings.TrimSpace(reason), "\n")
	short := strings.TrimSpace(lines[0])
	truncated := len(lines) > 1
	if r := []rune(short); len(r) > maxLen {
		short = string(r[:maxLen])
		truncated = true
	}
	if truncated {
		short += " …"
	}
	return short
}

// fileSize returns the size of a file in bytes, or 0 if it can't be read or isn't a file
func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

// probeRuntime returns how long ffprobe thinks a file is in seconds, or 0 if it can't tell.
// it's only an estimate for a bad file: usually what the header says it should be, not how
// much of it plays. this runs even with ffprobe checks off, since it's only for reporting
func probeRuntime(path string) int64 {
	ctx, cancel := context.WithTimeout(context.Background(), ffprobeTimeout)
	defer cancel()
	data, err := ffprobe.ProbeURL(ctx, path)
	if err != nil || data.Format == nil || data.Format.DurationSeconds <= 0 {
		return 0
	}
	// anything under a second still counts as 1, since 0 means unknown
	return int64(math.Max(1, math.Round(data.Format.DurationSeconds)))
}

func (c *Checkrr) recordBadFile(path string, fileType string, reason string, size int64, runtime int64) {

	bad := BadFile{}
	if fileType != "unknown" {
		bad.Reacquire = true
	} else {
		bad.Reacquire = false
	}

	bad.Service = fileType
	bad.FileExt = filepath.Ext(path)
	bad.Date = time.Now().UTC().Unix() // put this in UTC for the webui to render in local later
	bad.Reason = reason
	bad.Size = size
	bad.Runtime = runtime

	err := c.DB.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("Checkrr-files"))
		j, e := json.Marshal(bad)
		if e == nil {
			err := b.Put([]byte(path), j)
			return err
		}
		return nil
	})

	if err != nil {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "DBFailure",
			TemplateData: map[string]interface{}{
				"Error": err.Error(),
			},
		})
		c.Logger.WithFields(log.Fields{"DB Update": "Failure"}).Warn(message)
	}
	if len(c.config.String("csvfile")) > 0 {
		log.Debug("writing bad file to csv")
		c.csv.Write(path, fileType, size, runtime, reason)
	}
}

func (c *Checkrr) validateFFmpegDevice() {
	// only vaapi/qsv (on linux) take a device path. cuda, vulkan and opencl take an index
	// or name (0, 0.0, etc) so there's nothing to stat. hand those straight to ffmpeg
	if !filepath.IsAbs(c.ffMpegHwaccelDevice) {
		return
	}

	info, err := os.Stat(c.ffMpegHwaccelDevice)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckHwaccelDeviceMissing",
				TemplateData: map[string]interface{}{
					"Device": c.ffMpegHwaccelDevice,
				},
			})
			c.Logger.WithFields(log.Fields{
				"ffmpeg-hwaccel-device": c.ffMpegHwaccelDevice,
			}).Warn(message)
		} else {
			message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID: "CheckHwaccelDeviceStat",
				TemplateData: map[string]interface{}{
					"Device": c.ffMpegHwaccelDevice,
					"Error":  err.Error(),
				},
			})
			c.Logger.WithFields(log.Fields{
				"ffmpeg-hwaccel-device": c.ffMpegHwaccelDevice,
			}).Warn(message)
		}
		c.ffMpegHwaccel = "none" // fallback to none and continue with software decoding
		return
	}

	if info.Mode()&os.ModeCharDevice == 0 {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckHwaccelDeviceInvalid",
			TemplateData: map[string]interface{}{
				"Device": c.ffMpegHwaccelDevice,
			},
		})
		c.Logger.WithFields(log.Fields{
			"ffmpeg-hwaccel-device": c.ffMpegHwaccelDevice,
		}).Warn(message)
		c.ffMpegHwaccel = "none"
		return
	}

	f, err := os.OpenFile(c.ffMpegHwaccelDevice, os.O_RDWR, 0)
	if err != nil {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckHwaccelDeviceOpen",
			TemplateData: map[string]interface{}{
				"Device": c.ffMpegHwaccelDevice,
				"Error":  err.Error(),
			},
		})
		c.Logger.WithFields(log.Fields{
			"ffmpeg-hwaccel-device": c.ffMpegHwaccelDevice,
		}).Warn(message)
		c.ffMpegHwaccel = "none"
		return
	}
	f.Close()
}

// ffmpegCheck decodes a file with ffmpeg and returns what is wrong with it, or "" if nothing
// is. err means ffmpeg couldn't do the check at all, so the file should not be called bad.
// it also returns how many seconds got decoded if the window asks for it.
func (c *Checkrr) ffmpegCheck(path string, window ffmpegWindow) (string, float64, error) {
	reason, decoded, err := c.ffmpegDecode(path, window, c.ffMpegHwaccel)
	if err != nil || reason == "" || c.ffMpegHwaccel == "none" {
		return reason, decoded, err
	}

	// gpu and driver problems look just like a corrupt file, and a bad file gets deleted.
	// make sure software decoding agrees first
	softReason, decoded, err := c.ffmpegDecode(path, window, "none")
	if err == nil && softReason == "" {
		message := c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckFFmpegHwaccelMismatch",
			TemplateData: map[string]interface{}{
				"Path":  path,
				"Error": reason,
			},
		})
		c.Logger.WithFields(log.Fields{"ffmpeg-hwaccel": c.ffMpegHwaccel}).Warn(message)
	}
	return softReason, decoded, err
}

func (c *Checkrr) ffmpegDecode(path string, window ffmpegWindow, hwaccel string) (string, float64, error) {
	ctx := context.Background()
	if window.seconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(window.seconds+10)*time.Second)
		defer cancel()
	}

	args := c.buildFFmpegArgs(path, window, hwaccel)
	c.Logger.WithFields(log.Fields{"args": args}).Debug("ffmpeg arguments")

	var progress bytes.Buffer
	reason, err := runFFmpeg(ctx, args, &progress)
	decoded := decodedSeconds(progress.String())
	// If you seek past the end of a file that got cut off, ffmpeg decodes nothing and doesn't
	// consider that an error. We do, unless we ran out of time. That's just slow storage.
	if err == nil && reason == "" && window.start > 0 && decoded == 0 && ctx.Err() == nil {
		reason = c.Localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "CheckFFmpegNothingDecoded",
		})
	}
	return reason, decoded, err
}

func (c *Checkrr) buildFFmpegArgs(path string, window ffmpegWindow, hwaccel string) []string {
	args := []string{"-v", "error"}
	if window.measure {
		args = append(args, "-progress", "pipe:1", "-nostats")
	}

	if hwaccel != "none" {
		args = append(args,
			"-hwaccel", hwaccel,
			"-hwaccel_output_format", c.ffMpegHwaccelOutputFormat,
		)

		if c.ffMpegHwaccelDevice != "" {
			args = append(args, "-hwaccel_device", c.ffMpegHwaccelDevice)
		}
	}

	if window.start > 0 {
		args = append(args, "-ss", strconv.FormatFloat(window.start, 'f', 3, 64))
	}
	if window.seconds > 0 {
		args = append(args, "-t", strconv.FormatInt(window.seconds, 10))
	}

	return append(args, "-i", path, "-f", "null", "-")
}

const (
	// ffmpegExitErrorRate is ffmpeg giving up because most of the file failed to decode
	ffmpegExitErrorRate = 69
	// ffmpegExitInvalidData is AVERROR_INVALIDDATA, ffmpeg can't make sense of the file
	ffmpegExitInvalidData = 183
)

// runFFmpeg returns the first line ffmpeg printed. with -v error that means the file is
// corrupt, and no output means it's fine. err is only set when ffmpeg failed for a reason
// that isn't the file's fault.
func runFFmpeg(ctx context.Context, args []string, stdout io.Writer) (string, error) {
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stdout = stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	output := dropNullMuxerErrors(stderr.String())
	firstLine, _, _ := strings.Cut(output, "\n")
	firstLine = strings.TrimSpace(firstLine)

	// running out of time is expected for quick checks, go with whatever ffmpeg found so far
	if runErr == nil || ctx.Err() != nil {
		return firstLine, nil
	}

	if isCorruptExit(runErr, output) {
		if firstLine == "" {
			firstLine = "ffmpeg: " + runErr.Error()
		}
		return firstLine, nil
	}

	if firstLine != "" {
		return "", fmt.Errorf("ffmpeg: %w: %s", runErr, firstLine)
	}
	return "", fmt.Errorf("ffmpeg: %w", runErr)
}

// dropNullMuxerErrors removes anything the null muxer complained about. We throw the output
// away, so it doesn't matter if a couple frames share a timestamp. The file is still fine.
func dropNullMuxerErrors(output string) string {
	var kept []string
	dropped := false
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Last message repeated") {
			// this belongs to the line before it
			if dropped {
				continue
			}
		} else {
			dropped = strings.HasPrefix(line, "[null @ ")
		}
		if !dropped {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// isCorruptExit tells a file ffmpeg can't decode apart from ffmpeg failing for some other
// reason (missing, killed, permissions, no gpu). anything unexpected is not the file's fault,
// since a bad file gets deleted.
func isCorruptExit(err error, output string) bool {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return false
	}
	// windows keeps the whole 32 bit exit code, everything else only gets the low byte
	switch exitErr.ExitCode() & 0xff {
	case ffmpegExitErrorRate, ffmpegExitInvalidData:
		return true
	case 1:
		// older ffmpeg versions exit 1 for everything, so go by the last thing it said
		return strings.HasSuffix(output, "Invalid data found when processing input")
	}
	return false
}

type BadFile struct {
	FileExt   string `json:"fileExt"`
	Reacquire bool   `json:"reacquire"`
	Service   string `json:"service"`
	Date      int64  `json:"date"`
	Reason    string `json:"reason"`
	Size      int64  `json:"size,omitempty"`    // bytes. missing if unknown, or recorded before 3.7
	Runtime   int64  `json:"runtime,omitempty"` // estimated, in seconds. missing if unknown
}

// registerMatchers adds checkrr's own matchers to filetype.
func registerMatchers() {
	// I'm tired of waiting for filetype to support this. We'll force it by adding to the matchers on the fly.
	// TODO: if h2non/filetype#120 ever gets completed, remove this logic
	ts := filetype.AddType("ts", "MPEG-TS")
	m2ts := filetype.AddType("m2ts", "MPEG-TS")
	matchers.Video[ts] = mpegtsMatcher
	matchers.Video[m2ts] = mpegtsMatcher
	// filetype's mov matcher only accepts a few fixed header layouts; see quicktimeMatcher
	qt := filetype.AddType("qt", "video/quicktime")
	matchers.Video[qt] = quicktimeMatcher
}

// TODO: if h2non/filetype#120 ever gets completed, remove this logic
func mpegtsMatcher(buf []byte) bool {
	return len(buf) > 1 &&
		buf[0] == 0x47
}
