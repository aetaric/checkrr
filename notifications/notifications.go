package notifications

import (
	"github.com/aetaric/checkrr/logging"
	"github.com/knadh/koanf/v2"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"sync"
)

type Notification interface {
	Notify(string, string, string, string) bool
}

type Notifications struct {
	EnabledServices []Notification
	config          *koanf.Koanf
	Log             *logging.Log
	Localizer       *i18n.Localizer
	pending         *sync.WaitGroup
}

func (n Notifications) Notify(title string, description string, notifType string, path string) {
	for _, service := range n.EnabledServices {
		service.Notify(title, description, notifType, path)
	}
}

// Wait for anything still being sent in the background. run-once exits right after the
// run, so we would lose those otherwise.
func (n *Notifications) Wait() {
	if n.pending != nil {
		n.pending.Wait()
	}
}

func (n *Notifications) Connect() {
	n.pending = &sync.WaitGroup{}

	if len(n.config.Cut("discord").Keys()) != 0 {
		discord := DiscordWebhook{Log: n.Log, Localizer: n.Localizer}
		discord.FromConfig(*n.config.Cut("discord"))
		discordConnected := discord.Connect()

		if discordConnected {
			n.enable("discord", discord)
		}
	}

	if len(n.config.Cut("healthchecks").Keys()) != 0 {
		healthcheck := Healthchecks{}
		healthcheck.FromConfig(*n.config.Cut("healthchecks"))
		healthcheckConnected := healthcheck.Connect()
		if healthcheckConnected {
			n.enable("healthchecks", healthcheck)
		}
	}

	if len(n.config.Cut("telegram").Keys()) != 0 {
		telegram := Telegram{Log: n.Log, Localizer: n.Localizer}
		telegram.FromConfig(*n.config.Cut("telegram"))
		telegramConnected := telegram.Connect()
		if telegramConnected {
			n.enable("telegram", telegram)
		}
	}

	if len(n.config.Cut("webhook").Keys()) != 0 {
		webhook := Notifywebhook{Log: n.Log}
		webhook.FromConfig(*n.config.Cut("webhook"))
		webhookConnected := webhook.Connect()
		if webhookConnected {
			n.enable("webhook", webhook)
		}
	}

	if len(n.config.Cut("pushbullet").Keys()) != 0 {
		pushbullet := Pushbullet{Log: n.Log, Localizer: n.Localizer}
		pushbullet.FromConfig(*n.config.Cut("pushbullet"))
		pushbulletConnected := pushbullet.Connect()
		if pushbulletConnected {
			n.enable("pushbullet", pushbullet)
		}
	}

	if len(n.config.Cut("pushover").Keys()) != 0 {
		pushover := Pushover{Log: n.Log, Localizer: n.Localizer}
		pushover.FromConfig(*n.config.Cut("pushover"))
		pushoverConnected := pushover.Connect()
		if pushoverConnected {
			n.enable("pushover", pushover)
		}
	}

	if len(n.config.Cut("gotify").Keys()) != 0 {
		gotify := GotifyNotifs{Log: n.Log, Localizer: n.Localizer}
		gotify.FromConfig(*n.config.Cut("gotify"))
		gotifyConnected := gotify.Connect()
		if gotifyConnected {
			n.enable("gotify", gotify)
		}
	}

	if len(n.config.Cut("splunk").Keys()) != 0 {
		splunk := SplunkHEC{Log: n.Log, Localizer: n.Localizer, pending: n.pending}
		splunk.FromConfig(*n.config.Cut("splunk"))
		splunkConnected := splunk.Connect()
		if splunkConnected {
			n.enable("splunk", splunk)
		}
	}

	if len(n.config.Cut("ntfy").Keys()) != 0 {
		ntfy := NtfyNotifs{Log: n.Log, Localizer: n.Localizer}
		ntfy.FromConfig(*n.config.Cut("ntfy"))
		ntfyConnected := ntfy.Connect()
		if ntfyConnected {
			n.enable("ntfy", ntfy)
		}
	}

	if len(n.config.Cut("smtp").Keys()) != 0 {
		smtp := SMTPNotifs{Log: n.Log, Localizer: n.Localizer}
		smtp.FromConfig(*n.config.Cut("smtp"))
		smtpConnected := smtp.Connect()
		if smtpConnected {
			n.enable("smtp", smtp)
		}
	}
}

// enable adds a connected service. if the service's config has bundle: true it gets
// wrapped so its per-file notifications are held and sent as one summary per type
// at the end of the run (#127)
func (n *Notifications) enable(name string, service Notification) {
	if n.config.Bool(name + ".bundle") {
		service = newBundler(service, n.Localizer)
	}
	n.EnabledServices = append(n.EnabledServices, service)
}

func (n *Notifications) FromConfig(c *koanf.Koanf) {
	n.config = c
}
