package notifications

import (
	"strings"
	"sync"

	"github.com/nicksnyder/go-i18n/v2/i18n"
)

const (
	// bundleMaxItems and bundleMaxChars keep a summary under what the smallest services
	// accept (pushover caps messages at 1024 characters)
	bundleMaxItems = 10
	bundleMaxChars = 900
)

type bundledEvent struct {
	title       string
	description string
}

// bundler wraps a notification service and holds per-file events (reacquire,
// problemdetected, unknowndetected, ...) until the run ends, then sends one
// summary per type instead of one notification per file (#127).
// startrun and endrun still go out right away.
type bundler struct {
	service   Notification
	localizer *i18n.Localizer

	mu     sync.Mutex
	order  []string
	events map[string][]bundledEvent
}

func newBundler(service Notification, localizer *i18n.Localizer) *bundler {
	return &bundler{service: service, localizer: localizer, events: map[string][]bundledEvent{}}
}

func (b *bundler) Notify(title string, description string, notifType string, path string) bool {
	switch notifType {
	case "startrun":
		return b.service.Notify(title, description, notifType, path)
	case "endrun":
		// summaries go out before endrun so they show up as part of the run
		b.flush()
		return b.service.Notify(title, description, notifType, path)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if _, seen := b.events[notifType]; !seen {
		b.order = append(b.order, notifType)
	}
	b.events[notifType] = append(b.events[notifType], bundledEvent{title: title, description: description})
	return true
}

// flush sends one summary per held notification type and empties the buffer.
func (b *bundler) flush() {
	b.mu.Lock()
	order, events := b.order, b.events
	b.order, b.events = nil, map[string][]bundledEvent{}
	b.mu.Unlock()

	for _, notifType := range order {
		held := events[notifType]
		if len(held) == 0 {
			continue
		}
		if len(held) == 1 {
			// nothing to bundle, send it as is
			b.service.Notify(held[0].title, held[0].description, notifType, "")
			continue
		}

		title := b.localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "NotificationsBundleTitle",
			TemplateData: map[string]interface{}{
				"Title": held[0].title,
				"Count": len(held),
			},
		})
		b.service.Notify(title, b.summary(held), notifType, "")
	}
}

// summary lists the held events, one per line, cut off with "and N more" once it gets
// too long for the smaller services
func (b *bundler) summary(held []bundledEvent) string {
	var sb strings.Builder
	listed := 0
	for _, ev := range held {
		line := "- " + strings.ReplaceAll(strings.TrimSpace(ev.description), "\n", " ") + "\n"
		if listed == bundleMaxItems || (listed > 0 && sb.Len()+len(line) > bundleMaxChars) {
			break
		}
		sb.WriteString(line)
		listed++
	}
	if remaining := len(held) - listed; remaining > 0 {
		sb.WriteString(b.localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID: "NotificationsBundleMore",
			TemplateData: map[string]interface{}{
				"Count": remaining,
			},
		}))
	}
	return strings.TrimSpace(sb.String())
}
