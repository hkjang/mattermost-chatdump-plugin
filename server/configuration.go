package main

import (
	"reflect"
	"strings"

	"github.com/pkg/errors"
)

// configuration captures the plugin's external configuration as exposed in the Mattermost server
// configuration, as well as values computed from the configuration. Any public fields will be
// deserialized from the Mattermost server configuration in OnConfigurationChange.
//
// As plugins are inherently concurrent (hooks being called asynchronously), and the plugin
// configuration can change at any time, access to the configuration must be synchronized. The
// strategy used in this plugin is to guard a pointer to the configuration, and clone the entire
// struct whenever it changes. You may replace this with whatever strategy you choose.
//
// If you add non-reference types to your configuration struct, be sure to rewrite Clone as a deep
// copy appropriate for your types.
type configuration struct {
	EnableExport   *bool  `json:"EnableExport"`
	MaxWeeks       int    `json:"MaxWeeks"`
	DefaultWeeks   int    `json:"DefaultWeeks"`
	AllowedFormats string `json:"AllowedFormats"`
	DefaultFormat  string `json:"DefaultFormat"`
}

type exportSettings struct {
	Enabled        bool     `json:"enabled"`
	MaxWeeks       int      `json:"max_weeks"`
	DefaultWeeks   int      `json:"default_weeks"`
	AllowedFormats []string `json:"allowed_formats"`
	DefaultFormat  string   `json:"default_format"`
}

// Clone shallow copies the configuration. Your implementation may require a deep copy if
// your configuration has reference types.
func (c *configuration) Clone() *configuration {
	clone := *c
	return &clone
}

// getConfiguration retrieves the active configuration under lock, making it safe to use
// concurrently. The active configuration may change underneath the client of this method, but
// the struct returned by this API call is considered immutable.
func (p *Plugin) getConfiguration() *configuration {
	p.configurationLock.RLock()
	defer p.configurationLock.RUnlock()

	if p.configuration == nil {
		return &configuration{}
	}

	return p.configuration
}

// setConfiguration replaces the active configuration under lock.
//
// Do not call setConfiguration while holding the configurationLock, as sync.Mutex is not
// reentrant. In particular, avoid using the plugin API entirely, as this may in turn trigger a
// hook back into the plugin. If that hook attempts to acquire this lock, a deadlock may occur.
//
// This method panics if setConfiguration is called with the existing configuration. This almost
// certainly means that the configuration was modified without being cloned and may result in
// an unsafe access.
func (p *Plugin) setConfiguration(configuration *configuration) {
	p.configurationLock.Lock()
	defer p.configurationLock.Unlock()

	if configuration != nil && p.configuration == configuration {
		// Ignore assignment if the configuration struct is empty. Go will optimize the
		// allocation for same to point at the same memory address, breaking the check
		// above.
		if reflect.ValueOf(*configuration).NumField() == 0 {
			return
		}

		panic("setConfiguration called with the existing configuration")
	}

	p.configuration = configuration
}

// OnConfigurationChange is invoked when configuration changes may have been made.
func (p *Plugin) OnConfigurationChange() error {
	configuration := new(configuration)

	// Load the public configuration fields from the Mattermost server configuration.
	if err := p.API.LoadPluginConfiguration(configuration); err != nil {
		return errors.Wrap(err, "failed to load plugin configuration")
	}

	p.setConfiguration(configuration)

	return nil
}

func (c *configuration) exportSettings() exportSettings {
	enabled := true
	if c.EnableExport != nil {
		enabled = *c.EnableExport
	}

	maxWeeks := c.MaxWeeks
	if maxWeeks < 1 {
		maxWeeks = 12
	}

	defaultWeeks := c.DefaultWeeks
	if defaultWeeks < 1 {
		defaultWeeks = 4
	}
	if defaultWeeks > maxWeeks {
		defaultWeeks = maxWeeks
	}

	allowedFormats := parseAllowedFormats(c.AllowedFormats)
	defaultFormat := normalizeExportFormat(c.DefaultFormat)
	if defaultFormat == "" {
		defaultFormat = "json"
	}
	if !containsFormat(allowedFormats, defaultFormat) {
		defaultFormat = allowedFormats[0]
	}

	return exportSettings{
		Enabled:        enabled,
		MaxWeeks:       maxWeeks,
		DefaultWeeks:   defaultWeeks,
		AllowedFormats: allowedFormats,
		DefaultFormat:  defaultFormat,
	}
}

func parseAllowedFormats(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{"txt", "json", "csv"}
	}

	allowed := make([]string, 0, 3)
	seen := map[string]struct{}{}
	for _, token := range strings.Split(raw, ",") {
		format := normalizeExportFormat(token)
		if format == "" {
			continue
		}
		if _, ok := seen[format]; ok {
			continue
		}
		seen[format] = struct{}{}
		allowed = append(allowed, format)
	}

	if len(allowed) == 0 {
		return []string{"txt", "json", "csv"}
	}

	return allowed
}

func normalizeExportFormat(raw string) string {
	format := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), ".")
	switch format {
	case "txt", "json", "csv":
		return format
	default:
		return ""
	}
}

func containsFormat(formats []string, target string) bool {
	for _, format := range formats {
		if format == target {
			return true
		}
	}

	return false
}
